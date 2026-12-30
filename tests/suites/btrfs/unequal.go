// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B49",
		Name:    "btrfs-unequal-disks",
		OnlyEnc: "none",
		Run:     testUnequal,
		Title: "RAID volumes whose disks have different sizes get full: the free space shown can really be used, and what was " +
			"accepted is stored",
	})
}

// unequal has arrays with about 460 MiB of space each. If one just adds up the disks' free space it
// looks like a lot more, as the rest of the largest disks can't be used.
var unequal = []struct {
	name, profile string
	sizes         []int64
}{
	{"raid1", "raid1", []int64{512 * mib, 1536 * mib}},
	{"raid1c3", "raid1c3", []int64{512 * mib, 1024 * mib, 1536 * mib}},
	{"raid0", "raid1+raid0", []int64{256 * mib, 1536 * mib}},
	{"raid5", "raid5", []int64{256 * mib, 1024 * mib, 1024 * mib}},
	{"raid10", "raid10", []int64{256 * mib, 256 * mib, 1024 * mib, 1024 * mib}},
}

// filledRE matches the line that full.exe prints after filling the volume for the first time.
var filledRE = regexp.MustCompile(`round 1: (\d+) MB free, (\d+) MB written`)

func testUnequal(c *harness.Ctx) {
	for _, u := range unequal {
		a := createArrayOf(c, "b49"+u.name, u.profile, u.sizes)

		var numbers []int

		for i, img := range a.images {
			numbers = append(numbers, c.Attach(a.getDiskID(i), img, harness.DiskOpts{}))
		}

		c.Must(btrfsfs.Btrfs{}.MountOwnVolume(c.Guest, numbers[0], 1, a.letter), "mounting %s", u.name)

		command := fmt.Sprintf(`%s %s:\full 2 %d 2>&1 | Out-String -Width 400`, c.Tool("full.exe"), a.letter, c.Seed)
		out := c.RunPS(command, 15*time.Minute).Stdout

		c.Logf("B49 %s: %s", u.name, strings.TrimSpace(out))
		c.Expect(strings.Contains(out, "FULL_OK"), "B49 %s: %s", u.name, out)

		found := filledRE.FindStringSubmatch(out)
		c.Expect(found != nil, "B49 %s: %s", u.name, out)

		free, _ := strconv.Atoi(found[1])
		written, _ := strconv.Atoi(found[2])
		c.Expect(free < written*5/4, "B49 %s: %d MB were shown as free, but only %d MB fit", u.name, free, written)
		checkClean(c, a.letter, "B49 "+u.name)
		a.dismount()

		for i := range a.images {
			c.Detach(a.getDiskID(i))
		}
	}
}
