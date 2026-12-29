// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B41",
		Name:    "btrfs-buffers",
		OnlyEnc: "none",
		Run:     testBuffers,
		Title: "programs that write and read without the cache, on every profile: with a buffer that changes while it is written, whose " +
			"file can be read afterwards all the same, and with buffers that begin in the middle of a page",
	})
}

func testBuffers(c *harness.Ctx) {
	var faults []string

	for _, setup := range append([]raid{{profile: "single", disks: 1}, {profile: "raid0", disks: 2}}, redundant...) {
		a := newArray(c, "b41"+setup.profile, setup.profile, setup.disks)

		for tool, want := range map[string]string{"changing": "write_errors=0 unreadable=0", "unaligned": "failed=0 wrong=0"} {
			out := strings.ReplaceAll(runTool(c, tool, a.letter+`:\`+tool+".bin"), "\r", "")

			c.Logf("B41 %s: %s", setup.profile, strings.TrimSpace(out))

			if !strings.Contains(out, want+"\n") {
				faults = append(faults, setup.profile+": "+out)
			}
		}

		a.finish()
	}

	c.Expect(len(faults) == 0, "B41: %s", strings.Join(faults, "; "))
}
