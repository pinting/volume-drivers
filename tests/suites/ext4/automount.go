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

// diskParts are partitions with these file systems, for an MBR (of type typ) or a GPT.
func diskParts(typ byte, parts ...ext4Part) (out []image.Part) {
	for _, p := range parts {
		out = append(out, image.Part{Source: p.img, Size: p.size, MBR: typ, GPT: "8300"})
	}

	return out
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

	a, b, other := partA, partB, otherPart
	mbr := func(typ byte, sector int) func(string) error {
		return func(d string) error {
			_, err := image.CreateMBRDisk(d, diskParts(typ, a), diskSizeFor([]ext4Part{a}), sector)

			return err
		}
	}

	whole := func(d string) error { return image.CopyRegion(a.img, 0, d, 0, a.size, true) }
	layouts := []diskLayout{
		{name: "MBR 0x83", verifyReplug: true, build: mbr(0x83, 512), expected: map[int]ext4img.Tree{1: wantA}},
		{name: "GPT Linux (two ext4 + one non-ext4)", verifyReplug: true, expected: map[int]ext4img.Tree{1: wantA, 3: wantB},
			build: func(d string) error {
				_, err := image.CreateGPTDisk(d, diskParts(0x83, a, other, b), diskSizeFor([]ext4Part{a, b, other}))

				return err
			}},
		{name: "MBR logical partitions", expected: map[int]ext4img.Tree{1: wantB, 3: wantA},
			build: func(d string) error {
				_, err := image.CreateLogicalDisk(d, diskParts(0x83, b, other, a), diskSizeFor([]ext4Part{a, b, other})+4*image.MiB, 512)

				return err
			}},
		{name: "ext4 in basic-data partition (MBR 0x07)", build: mbr(0x07, 512), expected: map[int]ext4img.Tree{1: wantA}},
		{name: "partitionless fixed disk", build: whole, expected: map[int]ext4img.Tree{0: wantA}},
		{name: "partitionless removable disk (superfloppy)", opts: harness.DiskOpts{Removable: true}, build: whole,
			expected: map[int]ext4img.Tree{1: wantA}},
		{name: "4Kn sectors, MBR 0x83", opts: harness.DiskOpts{Sector: 4096}, build: mbr(0x83, 4096), expected: map[int]ext4img.Tree{1: wantA}},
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
		c.Must(c.Guest.WaitDiskGone(vm.GetSerial(id), time.Minute), "unplugging")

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
