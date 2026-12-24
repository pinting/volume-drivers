// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B23",
		Name:    "btrfs-log-tree",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     logTree,
		Title: "a volume that Linux left with a log tree, as after a crash: it can be read, but not written to, and nothing on the disk " +
			"changes; without the log it can be written to again",
	})
}

// setLogRoot has the superblocks of a file system image point at a log tree (0: at none).
func setLogRoot(c *harness.Ctx, img string, off int64, root uint64) {
	f, err := os.OpenFile(img, os.O_RDWR, 0)
	c.Must(err, "opening the file system")
	defer f.Close()
	for _, at := range []int64{64 << 10, 64 << 20} {
		sb := make([]byte, 4096)
		_, err := f.ReadAt(sb, off+at)
		c.Must(err, "reading a superblock")
		c.Expect(string(sb[0x40:0x48]) == "_BHRfS_M", "no superblock at %d", at)
		binary.LittleEndian.PutUint64(sb[0x60:], root)
		binary.LittleEndian.PutUint32(sb, crc32.Checksum(sb[0x20:], crc32.MakeTable(crc32.Castagnoli)))
		_, err = f.WriteAt(sb, off+at)
		c.Must(err, "writing a superblock")
	}
}

func logTree(c *harness.Ctx) {
	const size = 256 * mib
	dumps := c.Bugchecks()
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 2300, 777777), "dir/b.txt": []byte("from Linux")}
	part, disk := c.Path("b23_fs.img"), c.Path("b23.img")
	defer os.Remove(part)
	defer os.Remove(disk)
	b := btrfsfs.Btrfs{}
	c.Must(b.Mkfs(part, size, "B23", 512, files), "making the file system")
	offs, err := image.GPTDisk(disk, []image.Part{{Source: part, Size: size, GPT: "8300"}}, size+4*mib)
	c.Must(err, "making the disk")
	setLogRoot(c, disk, offs[0], 30<<20) // (nobody follows it)
	before, err := image.FileSHA256(disk)
	c.Must(err, "hashing the disk")

	letter := c.Letter()
	mount := func() {
		n := c.Attach("b23", disk, harness.DiskOpts{NVMe: true})
		c.Must(b.MountOwnVolume(c.G, n, 1, letter), "mounting")
	}
	unmount := func() {
		c.Must(b.UnmountOwnVolume(c.G, c.DiskNumber("b23"), letter), "unmounting")
		c.Detach("b23")
	}
	try := fmt.Sprintf(`$r = @(foreach ($s in { [IO.File]::WriteAllText('%[1]s:\new.txt', 'x') }, { [IO.File]::Delete('%[1]s:\a.bin') }, { [IO.File]::Move('%[1]s:\a.bin', '%[1]s:\c.bin') },
    { [IO.File]::SetLastWriteTime('%[1]s:\dir\b.txt', '2001-01-01') }) { try { & $s; 'done' } catch { 'refused' } })
$r -join ' '`, letter)

	mount()
	for name, h := range files.Tree() {
		c.Expect(c.SHA(letter+`:\`+strings.ReplaceAll(name, "/", `\`)) == h, "B23: %s reads wrong", name)
	}
	out := strings.TrimSpace(c.PS(try, time.Minute).Stdout)
	c.Expect(out == "refused refused refused refused", "B23: changes to a volume with a log tree: %s", out)
	unmount()
	after, err := image.FileSHA256(disk)
	c.Must(err, "hashing the disk")
	c.Expect(after == before, "B23: the disk was written to")

	setLogRoot(c, disk, offs[0], 0) // (as once Linux has replayed it)
	mount()
	out = strings.TrimSpace(c.PS(fmt.Sprintf(`[IO.File]::WriteAllText('%s:\new.txt', 'x'); 'done'`, letter), time.Minute).Stdout)
	c.Expect(out == "done", "B23: the volume can't be written to without the log: %s", out)
	unmount()
	c.Must(image.CopyRegion(disk, offs[0], part, 0, size, false), "copying the file system")
	c.HostCheckFS(part, "B23")
	c.ExpectNoNewBugchecks(dumps)
}
