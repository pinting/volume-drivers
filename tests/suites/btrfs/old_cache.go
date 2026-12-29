// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:   "B32",
		Name: "btrfs-old-cache",
		Run:  testOldCache,
		Title: "volumes with the free space cache of before 2021 and no free space tree: many commits, a disk that is nearly " +
			"full, snapshots and a balance; Linux finds the cache right",
	})
}

// testOldCache tests volumes with the old free space cache, created by older versions of Linux.
// btrfs check compares this with what's in use, if it was written by the last commit.
func testOldCache(c *harness.Ctx) {
	c.FS = btrfsfs.New("-O", "^free-space-tree,^block-group-tree")

	checkOldCacheNearlyFull(c)
	checkOldCacheStress(c)
}

func checkOldCacheNearlyFull(c *harness.Ctx) {
	// only chunks of at least 100 MB have a cache, and the size of a chunk is a tenth of the volume
	v := c.NewVolume(harness.VolumeSpec{ID: "b32", Size: 2 << 30})

	for round := range 3 {
		logTool(c, "nearfull", fmt.Sprintf("%s %d 250", v.Letter, c.Seed+uint64(round)))
		logTool(c, "commits", v.Letter+" 300")
		v.Eject()
		checkOldCache(c, v)
		v.Insert()
	}

	checkClean(c, v.Letter, "in the end")
	verifyVolume(c, v, c.HashGuestTree(v.Letter+`:\`), "B32, nearly full")
}

// checkOldCache makes Linux check the cache, which it only does if this is from the last commit.
func checkOldCache(c *harness.Ctx, v *harness.Volume) {
	ok, out := v.HostCheckResult()

	c.Expect(ok, "B32: btrfs check: %s", report.Tail(out, 2000))
	c.Expect(strings.Contains(out, "checking free space cache"), "B32: the volume has no old cache: %s", out)
	c.Expect(!strings.Contains(out, "space cache will be invalidated"), "B32: the cache isn't of the last commit: %s", out)
}

func checkOldCacheStress(c *harness.Ctx) {
	v, out, ok := stressVolume(c, "b32s", "90")

	c.Expect(ok, "B32: btrtest stress failed:\n%s", out)
	checkClean(c, v.Letter, "after the stress")
	verifyVolume(c, v, c.HashGuestTree(v.Letter+`:\`), "B32, stress")
}

func logTool(c *harness.Ctx, command, args string) {
	out := runTool(c, command, args)

	c.Logf("%s: %s", c.Test.ID, strings.TrimSpace(findField(out, `(`+strings.ToUpper(command)+` .*)`)))
}
