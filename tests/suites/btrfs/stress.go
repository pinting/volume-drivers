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

// checkSnapshotStress writes files and creates snapshots, which are also deleted while files are
// being written, as in B8. btrtest checks each file and snapshot against its model. This doesn't
// include a balance, as B8 already runs one during writes. Also, the chunks fill the whole 1 GiB
// afterwards, and so it would end with "disk full", like on Linux. B4 tests balancing.
func checkSnapshotStress(c *harness.Ctx) {
	v, out, ok := stressVolume(c, "b10", "150 wutrdcvfs")

	c.Expect(ok, "B10: btrtest stress failed:\n%s", report.Tail(out, 2000))
	c.Logf("B10: %s", strings.TrimSpace(findField(out, `(STRESS .*)`)))
	checkClean(c, v.Letter, "in the end")
	verifyVolume(c, v, c.HashGuestTree(v.Letter+`:\`), "B10")
}

// checkFullStress has several writers fill the volume, twice, and checks that everything they wrote
// is still there. It uses a separate volume, as the snapshots kept on the other one can take up
// most of the space.
func checkFullStress(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b10f", Size: 1 << 30})

	c.MustRunPS(renderPS(`New-Item -ItemType Directory {{l}}:\full, {{l}}:\fullc | Out-Null`, v.Letter), time.Minute)
	runFullStress(c, v.Path("full"), "plain")

	// Repeat this with compression. The data compresses to about half of its size, so the files stay
	// compressed.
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
