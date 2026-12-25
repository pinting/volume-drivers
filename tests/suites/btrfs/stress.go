// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "B10",
		Name:  "btrfs-stress",
		Run:   testStress,
		Title: "writers against a model in a subvolume, with clones, and snapshots taken and checked on the way; then several writers at \"disk full\", plain and compressed: nothing is lost, it stays consistent",
	})
}

func testStress(c *harness.Ctx) {
	checkSnapshotStress(c)
	checkFullStress(c)
}

// checkSnapshotStress has writers and snapshots (btrtest checks every file and snapshot against its model), deleted
// again while the files are written (B8 too). No balance: B8 has one during writes, and afterwards the chunks fill the
// 1 GiB, so it ends in "disk full" - as on Linux (B4 balances).
func checkSnapshotStress(c *harness.Ctx) {
	v, out, ok := stressVolume(c, "b10", "150 wutrdcvfs")

	c.Expect(ok, "B10: btrtest stress failed:\n%s", report.Tail(out, 2000))
	c.Logf("B10: %s", strings.TrimSpace(findField(out, `(STRESS .*)`)))
	checkClean(c, v.Letter, "in the end")
	verifyVolume(c, v, c.HashGuestTree(v.Letter+`:\`), "B10")
}

// checkFullStress has several writers until the volume is full, twice: what each wrote stays. It is a volume of its
// own, as the snapshots kept on the other one can take most of the space.
func checkFullStress(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b10f", Size: 1 << 30})

	c.MustRunPS(renderPS(`New-Item -ItemType Directory {{l}}:\full, {{l}}:\fullc | Out-Null`, v.Letter), time.Minute)
	runFullStress(c, v.Path("full"), "plain")

	// again with compression (what's written compresses to about half, so the files stay compressed)
	c.MustRunPS(renderPS(`Remove-Item -Recurse -Force {{l}}:\full`, v.Letter), 10*time.Minute)
	runTool(c, "compress", v.Path("fullc"))
	runFullStress(c, v.Path("fullc")+" half", "compressed")
	checkClean(c, v.Letter, "in the end")
	verifyVolume(c, v, c.HashGuestTree(v.Letter+`:\`), "B10")
}

func runFullStress(c *harness.Ctx, args, what string) {
	out := runTool(c, "fullstress", args)

	for _, line := range regexp.MustCompile(`FULLSTRESS round .*`).FindAllString(out, -1) {
		c.Logf("B10: %s: %s", what, strings.TrimSpace(line))
	}
}
