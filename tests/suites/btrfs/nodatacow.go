// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:   "B14",
		Name: "btrfs-nodatacow",
		Run:  testNoDataCOW,
		Title: "files that aren't copied on write (chattr +C), in many small extents between those of other files: writes over " +
			"several extents land in their own file only",
	})
}

const (
	cowPiece  = 64 << 10
	cowPieces = 64
)

// growInTurnsScript takes turns appending to three files, so that their extents alternate on the
// disk.
const growInTurnsScript = `
$ErrorActionPreference = 'Stop'
$f = @{}
foreach ($n in @('nocow\a.bin', 0xA1), @('nocow\b.bin', 0xB2), @('cow.bin', 0xC3)) {
    $b = New-Object byte[] {{piece}}
    for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = $n[1] }
    $f[$n[0]] = @([IO.File]::Create("{{l}}:\$($n[0])"), $b)
}
for ($i = 0; $i -lt {{pieces}}; $i++) {
    foreach ($n in 'nocow\a.bin', 'nocow\b.bin', 'cow.bin') {
        $f[$n][0].Write($f[$n][1], 0, {{piece}})
        $f[$n][0].Flush($true)
    }
}
$f.Values | ForEach-Object { $_[0].Close() }`

// testNoDataCOW uses two files in a directory without copy on write. The third file has checksums,
// so that Linux would notice if anything else was written to it.
func testNoDataCOW(c *harness.Ctx) {
	c.FS = btrfsfs.New("--inode-flags", "nodatacow:nocow")
	files := image.Files{"nocow/linux.bin": pattern.Bytes(c.Seed, 7700, 3*mib)}
	v := c.NewVolume(harness.VolumeSpec{ID: "b14", Size: 400 * mib, HostFiles: files})

	c.MustRunPS(renderPS(growInTurnsScript, v.Letter, "piece", cowPiece, "pieces", cowPieces), 10*time.Minute)

	for name, value := range map[string]byte{"nocow/a.bin": 0xA1, "nocow/b.bin": 0xB2, "cow.bin": 0xC3} {
		files[name] = bytes.Repeat([]byte{value}, cowPiece*cowPieces)
	}

	for _, o := range []overwrite{
		{
			name:       "nocow/a.bin",
			unbuffered: true,
			value:      0x11,
			writes: []span{
				{at: 32 << 10, length: 512 << 10},
				{at: 1*mib + 4096, length: 1 * mib},
				{at: 3*mib + 60<<10, length: 128 << 10},
			},
		},
		{
			name:  "nocow/b.bin",
			value: 0x22,
			writes: []span{
				{at: 32 << 10, length: 700 << 10},
				{at: 2*mib + 1000, length: 1*mib - 5000},
			},
		},
		{
			name:       "nocow/linux.bin",
			unbuffered: true,
			value:      0x33,
			writes: []span{
				{at: 1*mib - 4096, length: 1 * mib},
			},
		},
	} {
		o.run(c, v, files)
	}

	verifyVolume(c, v, files.Hash(), "B14")
}

type span struct {
	at     int
	length int
}

// overwrite is a series of writes, each of which starts in the middle of one extent and ends in
// another. Consecutive writes are never adjacent, as the cache manager would combine them.
type overwrite struct {
	name       string
	unbuffered bool
	value      byte
	writes     []span
}

const overwriteScript = `
$ErrorActionPreference = 'Stop'
$b = New-Object byte[] 1MB
for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = {{value}} }
$f = New-Object IO.FileStream('{{l}}:\{{name}}', [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite,
    [IO.FileShare]::ReadWrite, 4096, [IO.FileOptions]{{flags}})
foreach ($w in @({{writes}})) { $f.Position = $w[0]; $f.Write($b, 0, $w[1]); $f.Flush($true) }
$f.Close()`

// run writes to the file on the volume and makes the same change in files.
func (o overwrite) run(c *harness.Ctx, v *harness.Volume, files image.Files) {
	const noBuffering = 0x20000000 // FILE_FLAG_NO_BUFFERING

	flags := 0

	if o.unbuffered {
		flags = noBuffering
	}

	content := bytes.Clone(files[o.name])

	var writes []string

	for _, w := range o.writes {
		writes = append(writes, fmt.Sprintf(",@(%d, %d)", w.at, w.length))

		copy(content[w.at:w.at+w.length], bytes.Repeat([]byte{o.value}, w.length))
	}

	files[o.name] = content

	c.MustRunPS(renderPS(overwriteScript, v.Letter,
		"name", strings.ReplaceAll(o.name, "/", `\`),
		"value", o.value,
		"flags", flags,
		"writes", strings.Join(writes, "; "),
	), 5*time.Minute)
}
