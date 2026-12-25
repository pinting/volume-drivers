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
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B14",
		Name:   "btrfs-nodatacow",
		OnlyFS: "btrfs",
		Run:    nodatacow,
		Title: "files that aren't copied on write (chattr +C), in many small extents between those of other files: writes over " +
			"several extents land in their own file only",
	})

	harness.Register(harness.Test{
		ID:     "B15",
		Name:   "btrfs-many-links",
		OnlyFS: "btrfs",
		Run:    manyLinks,
		Title: "a file with so many hard links in one folder that their names don't fit into one item: made and deleted in one " +
			"commit with other files, and nothing of those is lost",
	})
}

// nodatacow grows three files in turns, a piece at a time, so that their extents alternate on the disk. The first
// two are in a folder without copy on write; the third has checksums, so that Linux would notice a stray write.
func nodatacow(c *harness.Ctx) {
	const piece, pieces = 64 << 10, 64
	c.FS = btrfsfs.With("--inode-flags", "nodatacow:nocow")
	v := c.NewVolume(harness.VolumeSpec{ID: "b14", Size: 400 * mib, HostFiles: image.Files{"nocow/linux.bin": pattern.Bytes(c.Seed, 7700, 3*mib)}})
	files := image.Files{"nocow/linux.bin": pattern.Bytes(c.Seed, 7700, 3*mib)}
	fill := map[string]byte{"nocow/a.bin": 0xA1, "nocow/b.bin": 0xB2, "cow.bin": 0xC3}

	for name, b := range fill {
		files[name] = bytes.Repeat([]byte{b}, piece*pieces)
	}

	c.MustRunPS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$f = @{}
foreach ($n in @('nocow\a.bin', 0xA1), @('nocow\b.bin', 0xB2), @('cow.bin', 0xC3)) {
    $b = New-Object byte[] %[2]d
    for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = $n[1] }
    $f[$n[0]] = @([IO.File]::Create("%[1]s:\$($n[0])"), $b)
}
for ($i = 0; $i -lt %[3]d; $i++) {
    foreach ($n in 'nocow\a.bin', 'nocow\b.bin', 'cow.bin') { $f[$n][0].Write($f[$n][1], 0, %[2]d); $f[$n][0].Flush($true) }
}
$f.Values | ForEach-Object { $_[0].Close() }`, v.Letter, piece, pieces), 10*time.Minute)

	// Writes that start in the middle of an extent and end in another one. No two that follow each other touch, or
	// the cache manager would make one of them.
	overwrite := func(name string, flags int, value byte, writes [][2]int) {
		var list []string

		for _, w := range writes {
			list = append(list, fmt.Sprintf(",@(%d, %d)", w[0], w[1]))

			copy(files[name][w[0]:w[0]+w[1]], bytes.Repeat([]byte{value}, w[1]))
		}

		c.MustRunPS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$b = New-Object byte[] %[5]d
for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = %[4]d }
$f = New-Object IO.FileStream('%[1]s:\%[2]s', [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite, [IO.FileShare]::ReadWrite, 4096, [IO.FileOptions]%[3]d)
foreach ($w in %[6]s) { $f.Position = $w[0]; $f.Write($b, 0, $w[1]); $f.Flush($true) }
$f.Close()`, v.Letter, strings.ReplaceAll(name, "/", `\`), flags, value, mib, "@("+strings.Join(list, "; ")+")"), 5*time.Minute)
	}

	const unbuffered = 0x20000000

	overwrite("nocow/a.bin", unbuffered, 0x11, [][2]int{{32 << 10, 512 << 10}, {1*mib + 4096, 1 * mib}, {3*mib + (60 << 10), 128 << 10}})
	overwrite("nocow/b.bin", 0, 0x22, [][2]int{{32 << 10, 700 << 10}, {2*mib + 1000, 1*mib - 5000}})
	overwrite("nocow/linux.bin", unbuffered, 0x33, [][2]int{{1*mib - 4096, 1 * mib}})
	verify(c, v, files.Hash(), "B14")
}

func manyLinks(c *harness.Ctx) {
	const links = 220
	long := strings.Repeat("a long name ", 9)
	v := c.NewVolume(harness.VolumeSpec{ID: "b15", Size: 400 * mib, HostFiles: image.Files{"links/many.txt": []byte("one file")}})
	files := image.Files{"links/many.txt": []byte("one file")}

	c.MustRunPS("Write-VolumeCache "+v.Letter, time.Minute)

	// all of this is one commit: the files that follow have higher inode numbers than the one with the links
	script := []string{"$ErrorActionPreference = 'Stop'", `Add-Type -Namespace W -Name K -MemberDefinition '[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] public static extern bool CreateHardLink(string n, string e, IntPtr s);'`,
		fmt.Sprintf(`foreach ($i in 0..%d) { if (-not [W.K]::CreateHardLink("%[2]s:\links\%[3]s$i.txt", '%[2]s:\links\many.txt', 0)) { throw "link $i" } }`, links-1, v.Letter, long),
		fmt.Sprintf(`mkdir %[1]s:\after | Out-Null; foreach ($i in 0..99) { [IO.File]::WriteAllText("%[1]s:\after\f$i.txt", "file $i") }`, v.Letter)}

	c.MustRunPS(strings.Join(script, "\n"), 5*time.Minute)

	for i := 0; i < links; i++ {
		files[fmt.Sprintf("links/%s%d.txt", long, i)] = []byte("one file")
	}

	for i := 0; i < 100; i++ {
		files[fmt.Sprintf("after/f%d.txt", i)] = []byte(fmt.Sprintf("file %d", i))
	}

	check := func(when string) {
		v.Remount()

		p := image.CompareTrees(files.Hash(), c.HashGuestTree(v.Letter+`:\`))

		c.Expect(len(p) == 0, "B15, %s: the files differ: %s", when, report.Head(strings.Join(p, "; "), 1500))
	}

	check("220 links made")

	// most of them deleted again, in no order, with other files made in the same commit
	c.MustRunPS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
foreach ($i in 0..%[1]d) { $k = ($i * 37) %% %[2]d; if ($k %% 11) { [IO.File]::Delete("%[3]s:\links\%[4]s$k.txt") } }
foreach ($i in 0..49) { [IO.File]::WriteAllText("%[3]s:\after\late$i.txt", "late $i") }`, links-1, links, v.Letter, long), 5*time.Minute)

	for i := 0; i < links; i++ {
		if i%11 != 0 {
			delete(files, fmt.Sprintf("links/%s%d.txt", long, i))
		}
	}

	for i := 0; i < 50; i++ {
		files[fmt.Sprintf("after/late%d.txt", i)] = []byte(fmt.Sprintf("late %d", i))
	}

	check("most of them deleted")
	v.Eject()
	v.LastVerify(files.Hash())
}
