// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B63",
		Name: "btrfs-overwriting",
		Run:  testOverwriting,
		Title: "threads that overwrite the same file at the same time, which has extended attributes and streams, while others read its " +
			"attributes: Windows doesn't crash, and nobody reads the attributes of two at once",
	})
}

func testOverwriting(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b63", Size: 400 * mib})
	out := runTool(c, "overwriting", v.Path("file.txt")+" 20")

	c.Logf("B63: %s", getLastLines(out, 2))
	c.Expect(strings.Contains(out, " wrong=0"), "B63: %s", out)
	v.Eject()
	v.LastVerify(image.Tree{"file.txt": image.HashBytes([]byte("last"))})
}
