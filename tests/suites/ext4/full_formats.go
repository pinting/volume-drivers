// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:   "E22",
		Name: "full-formats",
		Run:  testFullFormats,
		Title: "F38 (writers on a volume that gets full) without the blocks mkfs keeps for root, which hide what the driver " +
			"itself doesn't keep, and on ext3, whose files have block maps: nothing can be allocated before the data is written",
	})
}

func testFullFormats(c *harness.Ctx) {
	for _, format := range []struct {
		id      string
		extents bool
		opts    []string
	}{
		{id: "e22m0", extents: true, opts: []string{"-m", "0"}},
		{id: "e22k1", extents: true, opts: []string{"-m", "0", "-b", "1024"}},
		{id: "e22ext3", extents: false, opts: []string{"-t", "ext3", "-m", "0"}},
	} {
		c.FS = ext4fs.New(format.opts...)

		fs.RunFullDisk(c, format.id, format.extents)
	}
}
