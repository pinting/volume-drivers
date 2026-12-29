// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:   "B33",
		Name: "btrfs-kinds",
		Run:  testKinds,
		Title: "file systems that aren't made as Linux makes them today: as in 2013 and in 2020, with mixed block groups, with a " +
			"block group tree, with quotas; writers, snapshots and a balance, and Linux finds nothing wrong",
	})
}

// a ^ disables features that older versions of mkfs.btrfs didn't enable by default
var kinds = []linuxProfile{
	{name: "2013", options: []string{"-n", "4096", "-O", "^free-space-tree,^no-holes,^skinny-metadata,^extref"}},
	{name: "2020", options: []string{"-O", "^free-space-tree,^no-holes"}},
	{name: "mixed", options: []string{"-n", "4096", "-O", "mixed-bg"}},
	{name: "groups", options: []string{"-O", "block-group-tree"}},
	{name: "quota", options: []string{"-O", "quota"}},
}

func testKinds(c *harness.Ctx) {
	for _, kind := range kinds {
		c.Logf("B33 %s: mkfs.btrfs %s", kind.name, strings.Join(kind.options, " "))

		c.FS = btrfsfs.New(kind.options...)
		v, out, ok := stressVolume(c, "b33"+kind.name, "40")

		c.Expect(ok, "B33 %s: btrtest stress failed:\n%s", kind.name, report.Tail(out, 2000))
		c.Logf("B33 %s: %s", kind.name, strings.TrimSpace(findField(out, `(STRESS .*)`)))
		checkClean(c, v.Letter, kind.name)
		verifyVolume(c, v, c.HashGuestTree(v.Letter+`:\`), "B33 "+kind.name)
	}
}
