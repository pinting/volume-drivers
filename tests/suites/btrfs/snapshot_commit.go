// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"regexp"
	"strconv"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B65",
		Name: "btrfs-commit-after-snapshot",
		Run:  testCommitAfterSnapshot,
		Title: "a snapshot is taken of a file that is in 40,000 pieces, and every piece is written again: the commit doesn't take " +
			"much longer than without the snapshot, and both versions are right",
	})
}

var snapCommitRE = regexp.MustCompile(`SNAPCOMMIT plain=([\d.]+) shared=([\d.]+)`)

// testCommitAfterSnapshot is about the time that a commit needs to find out which extents both
// versions use. WinBtrfs went through all changed extents for each one in the snapshot.
func testCommitAfterSnapshot(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b65", Size: 1200 * mib})
	out := runTool(c, "snapcommit", fmt.Sprintf("%s 40000", v.Letter))
	found := snapCommitRE.FindStringSubmatch(out)

	c.Expect(found != nil, "snapcommit says:\n%s", out)

	plain, _ := strconv.ParseFloat(found[1], 64)
	shared, _ := strconv.ParseFloat(found[2], 64)

	c.Logf("B65: the commit took %.2f s, and %.2f s after the snapshot", plain, shared)
	c.Expect(shared < 3*plain+2, "B65: the commit after a snapshot took %.2f s, without one only %.2f s", shared, plain)
	checkClean(c, v.Letter, "after the snapshot")
	v.Eject()
	v.HostCheck()
}
