// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package formatting

import (
	"fmt"
	"os"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

const (
	nearSize   = 16 * mib
	targetSize = 64 * mib
)

// layout is a disk with a partition to be formatted between others.
type layout struct {
	id     string
	name   string
	opts   harness.DiskOpts
	create func(c *harness.Ctx, path, old string) region // returns the place of the target
}

var layouts = []layout{
	{
		// The disk does TRIM. The partitions touch each other, none of them is aligned, the target's size
		// isn't a multiple of 4 KiB, and they're not in the order of their numbers, one of which is missing.
		id: "packed", name: "GPT without gaps", opts: harness.DiskOpts{NVMe: true}, create: createPacked,
	},
	{
		// the table of each logical partition is in front of it
		id: "logical", name: "logical partitions", create: func(c *harness.Ctx, path, old string) region {
			offsets, err := image.CreateLogicalDisk(path, listThree(old, 0x83), targetSize+2*nearSize+8*mib, sector)

			c.Must(err, "creating the disk")

			return region{offsets[1], targetSize}
		},
	},
	{
		id: "4kn", name: "sectors of 4 KiB", opts: harness.DiskOpts{Sector: 4096}, create: func(c *harness.Ctx, path, old string) region {
			offsets, err := image.CreateMBRDisk(path, listThree(old, 0x07), targetSize+2*nearSize+2*mib, 4096)

			c.Must(err, "creating the disk")

			return region{offsets[1], targetSize}
		},
	},
}

func listThree(old string, typ byte) []image.Part {
	return []image.Part{
		{Source: old, Size: nearSize, MBR: typ},
		{Source: old, Size: targetSize, MBR: typ},
		{Source: old, Size: nearSize, MBR: typ},
	}
}

func createPacked(c *harness.Ctx, path, _ string) region {
	const (
		near  = nearSize / sector
		first = 2048
		start = first + near + 1
		count = targetSize/sector + 3
	)

	c.Must(image.CreatePlacedGPT(path, []image.Placed{
		{Number: 4, Start: first, Count: near + 1, GPT: "8300"},
		{Number: 2, Start: start, Count: count, GPT: "8300"},
		{Number: 1, Start: start + count, Count: near, GPT: "8300"},
		{Number: 6, Start: start + count + near + 5, Count: near, GPT: "8300"},
	}, targetSize+3*nearSize+3*mib), "creating the disk")

	return region{start * sector, count * sector}
}

// CheckLayouts formats partitions of disks that are full of data. Everything else on the disks has
// to stay as it was, including the partition tables and what's between the partitions.
func CheckLayouts(c *harness.Ctx, tool Tool) {
	data := pattern.Bytes(c.Seed, 271, targetSize)
	old := c.Path("old.img")

	c.Must(os.WriteFile(old, data, 0o644), "writing old data")

	defer os.Remove(old)

	for _, l := range layouts {
		path := c.Path(l.id + ".disk")
		target := l.create(c, path, old)

		fillGaps(c, path, data)

		disk := c.Attach(l.id, path, l.opts)
		device := fmt.Sprintf("disk%dp%d", disk, findNumber(c, disk, target.offset))
		others := rememberOutside(c, path, target)

		tool.mustRun(c, device)
		others.check(c, l.name+": after "+tool.Name)
		c.MustRunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", disk), time.Minute)
		c.Detach(l.id)
		others.check(c, l.name+": after unplugging the disk")
		tool.checkResult(c, path, target.offset, target.size)
		c.Logf("%s: %s only wrote to %s", l.name, tool.Name, device)
		c.Must(os.Remove(path), "removing the disk")
	}
}
