// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B59",
		Name: "btrfs-same-names",
		Run:  testSameNames,
		Title: "a program makes hundreds of files whose names have the same hash: at some point there's no room for another one, " +
			"which mustn't cost the ones before it or anything else on the volume",
	})
}

func testSameNames(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b59", Size: 400 * mib})

	c.Logf("B59: %s", joinLines(runTool(c, "samenames", v.Letter+`:\`)))

	files := c.HashGuestTree(v.Letter + `:\`)
	names := 0

	for path := range files {
		if strings.Contains(path, "bbbb") {
			names++
		}
	}

	c.Expect(names >= 30, "B59: only %d of the files are there", names)
	verifyVolume(c, v, files, "B59")
}
