// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B31",
		Name: "btrfs-same-hash",
		Run:  testSameHash,
		Title: "an extent with hundreds of references, as deduplication makes them, several of which have the same hash: added, " +
			"removed, moved by a balance, and each stays the one it is",
	})
}

// testSameHash counts the references on the host after each step. WinBtrfs used to find these by
// their hash alone, and so could mistake one for another. When that one was removed the commit
// failed and the volume became read-only.
func testSameHash(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b31", Size: 400 * mib})

	for _, step := range []string{"add", "change"} {
		runTool(c, "samehash", v.Letter+" "+step)
		v.Eject()
		v.HostCheck()
		v.Insert()
		runTool(c, "balance", v.Letter)
		v.Eject()
		v.HostCheck()
		v.Insert()
	}

	runTool(c, "samehash", v.Letter+" drop")
	v.Eject()
	v.LastCheck()
}
