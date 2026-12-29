// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"maps"
	"os"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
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

// diskLayout is an arrangement of filesystems on a disk.
type diskLayout struct {
	name   string
	opts   harness.DiskOpts
	build  func(disk string) error
	want   map[int]ext4img.Tree // by partition number
	replug bool                 // unplug the disk and check it again
}

func testAutomount(c *harness.Ctx) {
	source := prepareSource(c, ext4img.Opts{SmallFiles: 20, NoXattr: true}, "small")
	first := makePartition(c, "e1a", source, 64)
	second := makePartition(c, "e1b", source, 48, "-b", "1024")
	other := partition{name: "other", image: c.Path("e1_other.img"), size: 8 << 20}

	c.Must(os.WriteFile(other.image, pattern.Bytes(c.Seed, 61, int(other.size)), 0o644), "writing non-ext4 partition")

	for i, layout := range listLayouts(c, first, second, other) {
		checkLayout(c, fmt.Sprintf("e1%c", 'a'+i), layout)
	}

	for _, part := range []partition{first, second, other} {
		os.Remove(part.image)
	}
}

func listLayouts(c *harness.Ctx, first, second, other partition) []diskLayout {
	wantFirst, wantSecond := readHostTree(c, first.image, 512), readHostTree(c, second.image, 512)
	onlyFirst := map[int]ext4img.Tree{1: wantFirst}

	buildMBR := func(mbrType byte, sector int) func(string) error {
		return func(disk string) error {
			_, err := image.CreateMBRDisk(disk, listParts(mbrType, first), getDiskSize(first), sector)

			return err
		}
	}

	buildGPT := func(disk string) error {
		_, err := image.CreateGPTDisk(disk, listParts(0, first, other, second), getDiskSize(first, other, second))

		return err
	}

	buildLogical := func(disk string) error {
		size := getDiskSize(first, other, second) + 4*image.MiB
		_, err := image.CreateLogicalDisk(disk, listParts(0x83, second, other, first), size, 512)

		return err
	}

	buildWhole := func(disk string) error {
		return image.CopyRegion(first.image, 0, disk, 0, first.size, true)
	}

	return []diskLayout{
		{
			name:   "MBR 0x83",
			build:  buildMBR(0x83, 512),
			want:   onlyFirst,
			replug: true,
		},
		{
			name:   "GPT Linux (two ext4 + one non-ext4)",
			build:  buildGPT,
			want:   map[int]ext4img.Tree{1: wantFirst, 3: wantSecond},
			replug: true,
		},
		{
			name:  "MBR logical partitions",
			build: buildLogical,
			want:  map[int]ext4img.Tree{1: wantSecond, 3: wantFirst},
		},
		{
			name:  "ext4 in basic-data partition (MBR 0x07)",
			build: buildMBR(0x07, 512),
			want:  onlyFirst,
		},
		{
			name:  "partitionless fixed disk",
			build: buildWhole,
			want:  map[int]ext4img.Tree{0: wantFirst},
		},
		{
			name:  "partitionless removable disk (superfloppy)",
			opts:  harness.DiskOpts{Removable: true},
			build: buildWhole,
			want:  onlyFirst,
		},
		{
			name:  "4Kn sectors, MBR 0x83",
			opts:  harness.DiskOpts{Sector: 4096},
			build: buildMBR(0x83, 4096),
			want:  onlyFirst,
		},
	}
}

func checkLayout(c *harness.Ctx, id string, layout diskLayout) {
	disk := c.Path(id + ".disk")

	os.Remove(disk)
	c.Must(layout.build(disk), "%s: creating disk image", layout.name)

	letters := attachLayout(c, id, disk, layout, "")

	if layout.replug {
		pullDisk(c, id)

		// MountMgr should remember the assigned drive letters, using the ext4 volume's UUID.
		again := attachLayout(c, id, disk, layout, " after replug")

		c.Expect(maps.Equal(again, letters), "%s: remounted at %v, expected %v", layout.name, again, letters)
	}

	ejectDisk(c, id)
	checkDisk(c, disk, layout.name, true)
	c.DoneWith(disk)
}

// attachLayout attaches the disk, checks its volumes, and returns their drive letters by partition
// number.
func attachLayout(c *harness.Ctx, id, disk string, layout diskLayout, when string) map[int]string {
	volumes := waitVolumes(c, c.Attach(id, disk, layout.opts), len(layout.want), layout.name+when)
	letters := map[int]string{}

	for part, want := range layout.want {
		volume, mounted := volumes[part]

		c.Expect(mounted, "%s%s: partition %d not mounted (got %v)", layout.name, when, part, volumes)

		letters[part] = volume.Letter()

		checkTree(c, fmt.Sprintf("%s part %d%s", layout.name, part, when), want, readGuestTree(c, volume.Letter()))
	}

	return letters
}
