// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package btrfs holds tests only Btrfs has: what Linux makes of it, and Windows formatting it.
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

const mib = 1 << 20

func init() {
	harness.Register(harness.Test{
		ID:     "B1",
		Name:   "btrfs-linux",
		OnlyFS: "btrfs",
		Run:    linuxMade,
		Title:  "Btrfs as Linux makes it: subvolumes, zstd, lzo and zlib compression, every checksum type; read, changed, and verified by Linux's tools",
	})
	harness.Register(harness.Test{
		ID:     "B2",
		Name:   "btrfs-format",
		OnlyFS: "btrfs",
		Run:    formatted,
		Title:  "Windows formats Btrfs (format and mkbtrfs): the new file system is used, reopened, and verified by Linux's tools",
	})
}

// verify checks the files in the guest, reopens the volume, checks them again, and then on the host.
func verify(c *harness.Ctx, v *harness.Volume, want image.Tree, what string) {
	check := func(when string) {
		p := image.Compare(want, c.GuestTree(v.Letter+`:\`), "System Volume Information", "$RECYCLE.BIN")
		c.Expect(len(p) == 0, "%s, %s: the files differ: %s", what, when, report.Head(strings.Join(p, "; "), 1500))
	}
	check("as written")
	v.Remount()
	check("reopened")
	v.Unmount()
	v.Unplug()
	v.HostVerify(want, "System Volume Information", "$RECYCLE.BIN")
	v.Done()
}

func linuxMade(c *harness.Ctx) {
	text := bytes.Repeat([]byte("the same line again and again, which compresses well\n"), 40000)
	for i, p := range []struct {
		id   string
		opts []string
	}{
		{"zstd", []string{"--compress", "zstd", "--subvol", "rw:home", "--subvol", "rw:home/inner"}},
		{"lzo", []string{"--compress", "lzo", "--csum", "xxhash"}},
		{"zlib", []string{"--compress", "zlib", "--csum", "sha256", "--subvol", "rw:home"}},
		{"plain", []string{"--csum", "blake2", "-n", "65536"}},
	} {
		c.Logf("B1 %s: mkfs.btrfs %s", p.id, strings.Join(p.opts, " "))
		files := image.Files{
			"text.txt":                  text,
			"home/text.txt":             text[:700001],
			"home/random.bin":           pattern.Bytes(c.Seed, uint64(7000+i), 3*mib+17),
			"home/inner/ünicöde_日本.txt": []byte("Linux\n"),
			"home/gone.txt":             text[:100000],
			"empty":                     nil,
		}
		c.FS = btrfsfs.With(p.opts...)
		v := c.NewVolume(harness.VolumeSpec{ID: "b1" + p.id, Size: 400 * mib, HostFiles: files})
		for name, h := range files.Tree() {
			c.Expect(c.SHA(v.Path(strings.ReplaceAll(name, "/", `\`))) == h, "B1 %s: %s reads wrong", p.id, name)
		}

		// changes in the middle of (compressed) files, in the root and in the subvolumes
		c.MustPS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
foreach ($n in 'text.txt', 'home\text.txt', 'home\random.bin') {
    $f = [IO.File]::Open("%[1]s:\$n", 'Open', 'ReadWrite')
    $f.Position = 300001
    $b = New-Object byte[] 70000
    for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = 0x5A }
    $f.Write($b, 0, $b.Length)
    $f.Close()
}
[IO.File]::WriteAllText("%[1]s:\home\inner\new.txt", 'Windows')
Remove-Item "%[1]s:\home\gone.txt"
Move-Item "%[1]s:\empty" "%[1]s:\moved"
`, v.Letter), 5*time.Minute)
		for _, n := range []string{"text.txt", "home/text.txt", "home/random.bin"} {
			b := bytes.Clone(files[n])
			copy(b[300001:370001], bytes.Repeat([]byte{0x5A}, 70000))
			files[n] = b
		}
		files["home/inner/new.txt"] = []byte("Windows")
		files["moved"] = nil
		delete(files, "home/gone.txt")
		delete(files, "empty")
		verify(c, v, files.Tree(), "B1 "+p.id)
	}
}

func formatted(c *harness.Ctx) {
	tree := c.PushTree()
	for _, p := range []struct{ id, cmd string }{
		{"format", `format %s: /FS:Btrfs /Q /Y /V:NEW 2>&1 | Out-String`},
		{"mkbtrfs", `mkbtrfs.exe %s: NEW 2>&1 | Out-String`},
	} {
		v := c.NewVolume(harness.VolumeSpec{ID: "b2" + p.id[:2], Size: 400 * mib, HostFiles: image.Files{"old.txt": []byte("old")}})
		out := c.PS(fmt.Sprintf(p.cmd, v.Letter)+`; "RC=$LASTEXITCODE"`, 10*time.Minute).Stdout
		c.Expect(strings.Contains(out, "RC=0"), "B2 %s failed:\n%s", p.id, report.Tail(out, 2000))
		c.MustPS(fmt.Sprintf(`
for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }
if (-not (Test-Path %[1]s:\)) { throw 'no volume after formatting' }`, v.Letter), 2*time.Minute)
		c.CopyTree(v.Letter, "tree")
		verify(c, v, tree.Prefixed("tree"), "B2 "+p.id)
	}
}
