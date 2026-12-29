// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	register(harness.Test{
		ID:      "E9",
		Name:    "ext4-orphans",
		Run:     testOrphans,
		Reboots: true,
		Title:   "orphans: Linux orphan lists and orphan files cleaned at mount; Windows delete-on-close and POSIX delete; power cut with open-unlinked file recovers cleanly",
	})
}

func testOrphans(c *harness.Ctx) {
	checkOrphans(c, "list", "^orphan_file")
	checkOrphans(c, "file", "orphan_file")
	checkOrphanAfterPowerCut(c)
}

// checkOrphans checks that files which were deleted while still open get freed, both for Linux and
// for programs on Windows.
func checkOrphans(c *harness.Ctx, variant, feature string) {
	name := "e9_" + variant
	part := makePartition(c, name, "", 64, "-O", feature)

	changeWithWalker(c, part.image, name,
		"create orph 644",
		"write orph 0 524288 9",
		"hold orph",
		"unlink orph",
		"commit",
	)

	d := attachDisk(c, "e9"+variant, "E9 "+variant, part, harness.DiskOpts{})

	d.runTool("ORPHANS_OK", `orphans {{l}}:\`, 5*time.Minute)
	d.eject()
	d.finishClean()
}

func checkOrphanAfterPowerCut(c *harness.Ctx) {
	d := newDisk(c, "e9cut", "E9 cut", makePartition(c, "e9_cut", "", 128))
	cache := c.CacheDisk(d.id, d.path, 512)

	defer cache.Stop()

	d.attach(harness.DiskOpts{Cache: cache})
	d.holdUnlinked(c.Tool("e9_hold.txt"))

	result, err := c.VM.PowerCut([]*nbdcache.Server{cache}, c.Seed+99, 0.5)

	c.Must(err, "E9 power cut")
	c.Logf("E9 power cut: %v", result)
	d.find("after power cut")

	exists := strings.TrimSpace(d.mustRunPS(`Test-Path {{l}}:\unlinked.bin`, time.Minute))

	c.Expect(exists == "False", "E9 unlinked file reappeared after power cut (%s)", exists)
	d.eject()
	cache.Stop()
	d.finishClean()
}

// holdUnlinked starts a program that creates unlinked.bin, deletes it and keeps it open. It returns
// once this has happened.
func (d *testDisk) holdUnlinked(output string) int {
	d.c.Remove(output)

	pid := d.c.Spawn(d.render(d.c.Tool("e4test.exe")+` holdunlink {{l}}:\unlinked.bin`), output)

	d.c.WaitText(output, "HOLD_READY", 30*time.Second)

	return pid
}
