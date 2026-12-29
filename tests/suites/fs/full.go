// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F38",
		Name: "full-disk",
		Run:  func(c *harness.Ctx) { RunFullDisk(c, "f38", true) },
		Title: "writers on a volume that gets full, several times: what was accepted is stored, \"disk full\" is the only error, " +
			"files can still be renamed and deleted, and their space is used again",
	})
}

// RunFullDisk creates a volume with c.FS and fills it several times. preallocates means that it's
// possible to write to preallocated space in a file when the volume is otherwise full.
func RunFullDisk(c *harness.Ctx, id string, preallocates bool) {
	v := c.NewVolume(harness.VolumeSpec{ID: id, Size: 512 * MiB, NVMe: canUseNVMe(c)})
	command := fmt.Sprintf("%s %s 4 %d 2>&1 | Out-String -Width 400", c.Tool("full.exe"), v.Path("full"), c.Seed)
	out := c.RunPS(command, 15*time.Minute).Stdout

	c.Logf("%s: %s", id, strings.TrimSpace(out))
	c.Expect(strings.Contains(out, "FULL_OK"), "%s: %s", id, out)
	c.Expect(!preallocates || strings.Contains(out, " 0 refused"),
		"%s: a file that has its space can't be written: %s", id, out)

	checkSettled(c, v)
}
