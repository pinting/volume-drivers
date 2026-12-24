// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package btrfs holds tests only Btrfs has: what Linux makes of it, and Windows formatting it.
package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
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
		Title: "Windows formats Btrfs (format and mkbtrfs): the new file system is used, reopened, and verified by Linux's tools; " +
			"two volumes at once, of exactly 64 MB, in use, and with labels that are and aren't allowed",
	})
}

// verify checks the files in the guest, reopens the volume, checks them again, and then on the host.
func verify(c *harness.Ctx, v *harness.Volume, want image.Tree, what string) {
	check := func(when string) {
		p := image.Compare(want, c.GuestTree(v.Letter+`:\`))
		c.Expect(len(p) == 0, "%s, %s: the files differ: %s", what, when, report.Head(strings.Join(p, "; "), 1500))
	}
	check("as written")
	v.Remount()
	check("reopened")
	v.Unmount()
	v.Unplug()
	v.HostVerify(want)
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
		c.Logf("B1 %s: %s", p.id, strings.TrimSpace(btrtest(c, "reread", v.Path("text.txt")+" 20")))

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
		rc, out := c.Run(fmt.Sprintf(p.cmd, v.Letter), 10*time.Minute)
		c.Expect(rc == 0, "B2 %s failed:\n%s", p.id, report.Tail(out, 2000))
		c.MustPS(fmt.Sprintf(`
for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }
if (-not (Test-Path %[1]s:\)) { throw 'no volume after formatting' }`, v.Letter), 2*time.Minute)
		c.CopyTree(v.Letter, "tree")
		verify(c, v, tree.Prefixed("tree"), "B2 "+p.id)
	}
	formattedTwice(c)
}

// formattedTwice formats two partitions of exactly 64 MB, where the second superblock would begin, right after each
// other; then one with a label that's refused, and the other one while a file on it is open.
func formattedTwice(c *harness.Ctx) {
	img := c.Path("b2two.img")
	c.Must(image.Sparse(img, 140*mib), "creating the disk")
	defer os.Remove(img)
	n := c.Attach("b2two", img, harness.DiskOpts{})
	l1, l2 := c.Letter(), c.Letter()
	out := c.MustPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Initialize-Disk %[1]d -PartitionStyle MBR
foreach ($l in '%[2]s', '%[3]s') { "offset " + (New-Partition -DiskNumber %[1]d -Size 64MB -DriveLetter $l).Offset }
function Make { $o = cmd /c "mkbtrfs.exe $args 2>&1" | Out-String; if ($LASTEXITCODE) { throw "mkbtrfs $($args): $o" } }
function Ready($l) { for ($i = 0; $i -lt 30 -and -not (Test-Path "${l}:\"); $i++) { Start-Sleep 1 }; if (-not (Test-Path "${l}:\")) { throw "no volume $l after formatting" } }
Make '%[2]s:' "B$([char]0xFC)ro"; Make '%[3]s:' two
Ready '%[2]s'; Ready '%[3]s'
[IO.File]::WriteAllText('%[2]s:\keep.txt', 'kept'); [IO.File]::WriteAllText('%[3]s:\old.txt', 'old')
$ErrorActionPreference = 'Continue'
mkbtrfs.exe '%[2]s:' 'not/allowed' 2>&1 | Out-Null
if (-not $LASTEXITCODE) { throw 'a label with a slash was accepted' }
$ErrorActionPreference = 'Stop'
if ([IO.File]::ReadAllText('%[2]s:\keep.txt') -ne 'kept') { throw 'a refused label cost the files' }
$f = [IO.File]::Open('%[3]s:\old.txt', 'Open', 'ReadWrite', 'None')
Make '%[3]s:' two /nodesize:32768
try { $f.Close() } catch {}
Ready '%[3]s'
if (Test-Path '%[3]s:\old.txt') { throw 'the file is still there after formatting' }
[IO.File]::WriteAllText('%[3]s:\new.txt', 'new')`, n, l1, l2), 10*time.Minute)
	c.MustPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", n), time.Minute)
	c.Detach("b2two")

	disk, err := os.ReadFile(img)
	c.Must(err, "reading the disk")
	type super struct {
		label            string
		sector, nodeSize uint32
	}
	var ids []string
	for i, want := range []super{{"Büro", 4096, 16384}, {"two", 4096, 32768}} {
		var off int
		_, err := fmt.Sscanf(strings.Fields(out)[i*2+1], "%d", &off)
		c.Must(err, "the partitions' offsets")
		part := disk[off : off+64*mib]
		sb := part[64<<10:]
		label, _, _ := bytes.Cut(sb[0x12b:0x22b], []byte{0})
		got := super{string(label), binary.LittleEndian.Uint32(sb[0x90:]), binary.LittleEndian.Uint32(sb[0x94:])}
		c.Expect(got == want, "B2: partition %d was made as %v, not %v", i+1, got, want)
		ids = append(ids, fmt.Sprintf("%x", sb[0x20:0x30]), fmt.Sprintf("%x", sb[0xc9+66:0xc9+82]))
		p := c.Path(fmt.Sprintf("b2two%d.img", i))
		c.Must(os.WriteFile(p, part, 0o644), "writing the partition")
		c.HostCheckFS(p, fmt.Sprintf("b2two%d", i))
		os.Remove(p)
	}
	c.Expect(ids[0] != ids[2] && ids[1] != ids[3], "B2: two volumes have the same UUIDs: %v", ids)
}
