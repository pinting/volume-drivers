// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E1",
		Name:  "ext4-automount",
		Run:   testAutomount,
		Title: "automount across MBR/GPT/logical/basic-data/partitionless/4Kn layouts, multi-partition disks, hidden non-ext4 ignored, letter persistence across replug",
	})
}

type diskLayout struct {
	name         string
	build        func(diskPath string) error
	opts         harness.DiskOpts
	expected     map[int]ext4img.Tree // partition number -> expected manifest
	verifyReplug bool
}

func testAutomount(c *harness.Ctx) {
	src := e4source(c, ext4img.Opts{SmallFiles: 20, NoXattr: true}, "small")
	partA := mkfsExt4(c, "e1a", src, 64)
	partB := mkfsExt4(c, "e1b", src, 48, "-b", "1024")
	defer os.Remove(partA.img)
	defer os.Remove(partB.img)

	wantA := hostManifest(c, partA.img, 512)
	wantB := hostManifest(c, partB.img, 512)

	nonExt4 := c.Path("e1_other.img")
	c.Must(os.WriteFile(nonExt4, pattern.Bytes(c.Seed, 61, 8<<20), 0o644), "writing non-ext4 partition")
	defer os.Remove(nonExt4)
	otherPart := ext4Part{name: "other", img: nonExt4, size: 8 << 20}

	layouts := []diskLayout{
		{
			name:         "MBR 0x83",
			verifyReplug: true,
			build: func(d string) error {
				_, err := image.MBRDisk(d, []image.Part{{Source: partA.img, Size: partA.size, MBR: 0x83}}, diskSizeFor([]ext4Part{partA}), 512)
				return err
			},
			expected: map[int]ext4img.Tree{1: wantA},
		},
		{
			name:         "GPT Linux (two ext4 + one non-ext4)",
			verifyReplug: true,
			build: func(d string) error {
				parts := []image.Part{
					{Source: partA.img, Size: partA.size, GPT: "8300"},
					{Source: nonExt4, Size: otherPart.size, GPT: "8300"},
					{Source: partB.img, Size: partB.size, GPT: "8300"},
				}
				_, err := image.GPTDisk(d, parts, diskSizeFor([]ext4Part{partA, partB, otherPart}))
				return err
			},
			expected: map[int]ext4img.Tree{1: wantA, 3: wantB},
		},
		{
			name: "MBR logical partitions",
			build: func(d string) error {
				parts := []image.Part{
					{Source: partB.img, Size: partB.size, MBR: 0x83},
					{Source: nonExt4, Size: otherPart.size, MBR: 0x83},
					{Source: partA.img, Size: partA.size, MBR: 0x83},
				}
				_, err := image.MBRLogicalDisk(d, parts, diskSizeFor([]ext4Part{partA, partB, otherPart})+4*image.MiB, 512)
				return err
			},
			expected: map[int]ext4img.Tree{1: wantB, 3: wantA},
		},
		{
			name: "ext4 in basic-data partition (MBR 0x07)",
			build: func(d string) error {
				_, err := image.MBRDisk(d, []image.Part{{Source: partA.img, Size: partA.size, MBR: 0x07}}, diskSizeFor([]ext4Part{partA}), 512)
				return err
			},
			expected: map[int]ext4img.Tree{1: wantA},
		},
		{
			name: "partitionless fixed disk",
			build: func(d string) error {
				return image.CopyRegion(partA.img, 0, d, 0, partA.size, true)
			},
			expected: map[int]ext4img.Tree{0: wantA},
		},
		{
			name: "partitionless removable disk (superfloppy)",
			opts: harness.DiskOpts{Removable: true},
			build: func(d string) error {
				return image.CopyRegion(partA.img, 0, d, 0, partA.size, true)
			},
			expected: map[int]ext4img.Tree{1: wantA},
		},
		{
			name: "4Kn sectors, MBR 0x83",
			opts: harness.DiskOpts{Sector: 4096},
			build: func(d string) error {
				_, err := image.MBRDisk(d, []image.Part{{Source: partA.img, Size: partA.size, MBR: 0x83}}, diskSizeFor([]ext4Part{partA}), 4096)
				return err
			},
			expected: map[int]ext4img.Tree{1: wantA},
		},
	}

	for i, layout := range layouts {
		verifyAutomountLayout(c, fmt.Sprintf("e1%c", 'a'+i), layout)
	}
}

func verifyAutomountLayout(c *harness.Ctx, id string, layout diskLayout) {
	disk := c.Path(id + ".disk")
	os.Remove(disk)
	defer os.Remove(disk)

	c.Must(layout.build(disk), "%s: creating disk image", layout.name)
	diskNum := c.Attach(id, disk, layout.opts)
	vols := waitExt4Volumes(c, diskNum, len(layout.expected), layout.name)

	letters := map[int]string{}
	for part, want := range layout.expected {
		vol, ok := vols[part]
		c.Expect(ok, "%s: partition %d not mounted (got %v)", layout.name, part, vols)
		letters[part] = vol.Letter()
		expectManifest(c, fmt.Sprintf("%s part %d", layout.name, part), want, guestWalk(c, vol.Letter()+`:\`))
	}

	if layout.verifyReplug {
		// MountMgr should remember assigned drive letters via the ext4 volume UUID.
		c.Detach(id)
		c.Must(c.G.WaitDiskGone(vm.SerialOf(id), time.Minute), "unplugging")
		diskNum = c.Attach(id, disk, layout.opts)
		replugged := waitExt4Volumes(c, diskNum, len(layout.expected), layout.name+" after replug")
		for part, origLetter := range letters {
			c.Expect(replugged[part].Letter() == origLetter,
				"%s: partition %d remounted at %s:, expected %s:", layout.name, part, replugged[part].Letter(), origLetter)
		}
	}

	for part, want := range layout.expected {
		expectManifest(c, fmt.Sprintf("%s part %d final", layout.name, part), want, guestWalk(c, letters[part]+`:\`))
	}
	ejectAndDetach(c, id)
	verifyAllClean(c, disk, layout.name, true)
}
