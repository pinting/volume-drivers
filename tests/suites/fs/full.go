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
		Run:  fullDisk,
		Title: "writers on a volume that gets full, several times: what was accepted is stored, \"disk full\" is the only error, " +
			"files can still be renamed and deleted, and their space is used again",
	})
}

func fullDisk(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f38", Size: 512 * MiB, NVMe: fsxOnNVMe(c)})
	out := c.PS(fmt.Sprintf("%s %s 4 %d 2>&1 | Out-String -Width 400", c.Tool("full.exe"), v.Path("full"), c.Seed), 15*time.Minute).Stdout
	c.Logf("F38: %s", strings.TrimSpace(out))
	c.Expect(strings.Contains(out, "FULL_OK"), "F38: %s", out)
	settled(c, v)
}
