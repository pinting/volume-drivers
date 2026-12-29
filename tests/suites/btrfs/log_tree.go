// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B23",
		Name:    "btrfs-log-tree",
		OnlyEnc: "none",
		Run:     testLogTree,
		Title: "a volume that Linux left with a log tree, as after a crash: it can be read, but not written to, and nothing on the disk " +
			"changes; without the log it can be written to again",
	})
}

// setLogRoot sets the address of the log tree in all superblocks of an image, with 0 meaning that
// there isn't one.
func setLogRoot(c *harness.Ctx, img string, off int64, root uint64) {
	for _, at := range []int64{off + superblockAt, off + superblock2} {
		superblock, err := image.ReadAt(img, at, 4096)

		c.Must(err, "reading a superblock")
		c.Expect(string(superblock[0x40:0x48]) == "_BHRfS_M", "no superblock at %d", at)
		binary.LittleEndian.PutUint64(superblock[0x60:], root)
		signBlock(superblock)
		c.Must(image.WriteAt(img, at, superblock), "writing a superblock")
	}
}

const logTreeSize = 256 * mib

// tryChangesScript prints for each type of change whether it's refused.
const tryChangesScript = `
$changes = { [IO.File]::WriteAllText('{{l}}:\new.txt', 'x') },
    { [IO.File]::Delete('{{l}}:\a.bin') },
    { [IO.File]::Move('{{l}}:\a.bin', '{{l}}:\c.bin') },
    { [IO.File]::SetLastWriteTime('{{l}}:\dir\b.txt', '2001-01-01') }
$results = foreach ($change in $changes) { try { & $change; 'done' } catch { 'refused' } }
$results -join ' '`

func testLogTree(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 2300, 777777), "dir/b.txt": []byte("from Linux")}
	part, disk := c.Path("b23_fs.img"), c.Path("b23.img")

	defer os.Remove(part)
	defer os.Remove(disk)

	c.Must(btrfsfs.Btrfs{}.Mkfs(part, logTreeSize, "B23", 512, files), "making the file system")

	source := image.Part{Source: part, Size: logTreeSize, GPT: "8300"}
	offsets, err := image.CreateGPTDisk(disk, []image.Part{source}, logTreeSize+4*mib)

	c.Must(err, "making the disk")
	setLogRoot(c, disk, offsets[0], 30<<20) // nobody is going to read it
	checkWithLogTree(c, disk, files.Hash())
	setLogRoot(c, disk, offsets[0], 0) // as after Linux has replayed the log
	checkWithoutLogTree(c, disk)
	c.Must(image.CopyRegion(disk, offsets[0], part, 0, logTreeSize, false), "copying the file system")
	c.HostCheckFS(part, "B23")
}

// checkWithLogTree checks that files can be read but nothing can be changed.
func checkWithLogTree(c *harness.Ctx, disk string, want image.Tree) {
	before, err := image.HashFile(disk)

	c.Must(err, "hashing the disk")

	letter := mountLogDisk(c, disk)

	checkFiles(c, letter, want, "with a log tree")

	out := strings.TrimSpace(c.RunPS(renderPS(tryChangesScript, letter), time.Minute).Stdout)

	c.Expect(out == "refused refused refused refused", "B23: changes to a volume with a log tree: %s", out)
	unmountLogDisk(c, letter)

	after, err := image.HashFile(disk)

	c.Must(err, "hashing the disk")
	c.Expect(after == before, "B23: the disk was written to")
}

func checkWithoutLogTree(c *harness.Ctx, disk string) {
	letter := mountLogDisk(c, disk)
	out := c.RunPS(renderPS(`[IO.File]::WriteAllText('{{l}}:\new.txt', 'x'); 'done'`, letter), time.Minute).Stdout

	c.Expect(strings.TrimSpace(out) == "done", "B23: the volume can't be written to without the log: %s", out)
	unmountLogDisk(c, letter)
}

func mountLogDisk(c *harness.Ctx, disk string) string {
	letter := c.NextLetter()
	number := c.Attach("b23", disk, harness.DiskOpts{NVMe: true})

	c.Must(btrfsfs.Btrfs{}.MountOwnVolume(c.Guest, number, 1, letter), "mounting")

	return letter
}

func unmountLogDisk(c *harness.Ctx, letter string) {
	c.Must(btrfsfs.Btrfs{}.UnmountOwnVolume(c.Guest, c.DiskNumber("b23"), letter), "unmounting")
	c.Detach("b23")
}
