// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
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
			"copy, has all its files, and is whole again after the next commit",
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

	torn := bytes.Clone(whole)

	for i := 6 * 512; i < 7*512; i++ {
		torn[i] ^= 0x5a
	}

	c.Must(image.WriteAt(disk, at, torn), "damaging the superblock")

	letter := mountLogDisk(c, disk)

	checkFiles(c, letter, files.Hash(), "with a torn superblock")

	out := c.RunPS(renderPS(`[IO.File]::WriteAllText('{{l}}:\new.txt', 'x'); 'done'`, letter), time.Minute).Stdout

	c.Expect(strings.TrimSpace(out) == "done", "B40: the volume can't be written to: %s", out)
	unmountLogDisk(c, letter)

	again, err := image.ReadAt(disk, at, 4096)

	c.Must(err, "reading the superblock")

	signed := bytes.Clone(again)
	signBlock(signed)

	c.Expect(bytes.Equal(again, signed), "B40: the superblock is still damaged after a commit")
	c.Must(image.CopyRegion(disk, offsets[0], part, 0, logTreeSize, false), "copying the file system")
	c.HostCheckFS(part, "B40")
}
