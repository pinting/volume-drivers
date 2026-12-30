// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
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
		ID:      "B40",
		Name:    "btrfs-torn-superblock",
		OnlyEnc: "none",
		Run:     testTornSuperblock,
		Title: "a power cut has left half of the first superblock, as it can on disks with small sectors: the volume is mounted by its " +
			"copy, has all its files, and is whole again after the next commit. The same if nothing is written, and if the first superblock is an old one. " +
			"A copy that another file system has left behind isn't used",
	})
}

func testTornSuperblock(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 4000, 777777), "dir/b.txt": []byte("from Linux")}
	part, disk := c.Path("b40_fs.img"), c.Path("b40.img")

	defer os.Remove(part)
	defer os.Remove(disk)

	c.Must(btrfsfs.Btrfs{}.Mkfs(part, logTreeSize, "B40", 512, files), "making the file system")

	offsets, err := image.CreateGPTDisk(disk, []image.Part{{Source: part, Size: logTreeSize, GPT: "8300"}}, logTreeSize+4*mib)

	c.Must(err, "making the disk")

	at := offsets[0] + superblockAt
	whole, err := image.ReadAt(disk, at, 4096)

	c.Must(err, "reading the superblock")

	c.Must(image.WriteAt(disk, at, tear(whole)), "damaging the superblock")

	letter := mountLogDisk(c, disk)

	checkFiles(c, letter, files.Hash(), "with a torn superblock")

	out := c.RunPS(renderPS(`[IO.File]::WriteAllText('{{l}}:\new.txt', 'x'); 'done'`, letter), time.Minute).Stdout

	c.Expect(strings.TrimSpace(out) == "done", "B40: the volume can't be written to: %s", out)
	unmountLogDisk(c, letter)

	files["new.txt"] = []byte("x")
	current := intactSuperblock(c, disk, at, "after a commit")

	// Mounting has to repair it too, or Linux can't use the volume. Nothing gets written here.
	for _, first := range []struct {
		when string
		data []byte
	}{{"torn", tear(current)}, {"older than the copy", whole}} {
		c.Must(image.WriteAt(disk, at, first.data), "damaging the superblock")

		letter = mountLogDisk(c, disk)

		checkFiles(c, letter, files.Hash(), "with a superblock that is "+first.when)
		unmountLogDisk(c, letter)

		repaired := intactSuperblock(c, disk, at, "after mounting with one that is "+first.when)

		c.Expect(superblockGeneration(repaired) >= superblockGeneration(current), "B40: the superblock is still %s after a mount", first.when)
		c.Must(image.CopyRegion(disk, offsets[0], part, 0, logTreeSize, false), "copying the file system")
		c.HostCheckFS(part, "B40")
	}

	// This is what remains if a small file system is put where there was a larger one before.
	foreign := bytes.Clone(intactSuperblock(c, disk, offsets[0]+superblock2, "in the second place"))

	foreign[0x20] ^= 0xff
	binary.LittleEndian.PutUint64(foreign[0x48:], superblockGeneration(foreign)+1000)
	signBlock(foreign)
	c.Must(image.WriteAt(disk, offsets[0]+superblock2, foreign), "writing another file system's superblock")

	letter = mountLogDisk(c, disk)

	checkFiles(c, letter, files.Hash(), "with a newer superblock of another file system")
	unmountLogDisk(c, letter)
	c.Must(image.CopyRegion(disk, offsets[0], part, 0, logTreeSize, false), "copying the file system")
	c.HostCheckFS(part, "B40")
}

func tear(superblock []byte) []byte {
	torn := bytes.Clone(superblock)

	for i := 6 * 512; i < 7*512; i++ {
		torn[i] ^= 0x5a
	}

	return torn
}

func superblockGeneration(superblock []byte) uint64 {
	return binary.LittleEndian.Uint64(superblock[0x48:])
}

// intactSuperblock returns the first superblock, and fails the test if its checksum is wrong.
func intactSuperblock(c *harness.Ctx, disk string, at int64, when string) []byte {
	superblock, err := image.ReadAt(disk, at, 4096)

	c.Must(err, "reading the superblock")

	signed := bytes.Clone(superblock)
	signBlock(signed)

	c.Expect(bytes.Equal(superblock, signed), "B40: the superblock is damaged %s", when)

	return superblock
}
