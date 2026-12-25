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
		ID:   "F44",
		Name: "kernel-memory",
		Run:  testKernelMemory,
		Title: "each kind of request, hundreds of times, those that fail, too: none leaves memory of the kernel behind, " +
			"which would run out in the end on a computer that is on for weeks",
	})
}

func testKernelMemory(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f44", Size: 512 * MiB, NVMe: canUseNVMe(c)})
	command := fmt.Sprintf("%s %s 300 2>&1 | Out-String -Width 400", c.Tool("pool.exe"), v.Path("pool"))
	out := c.RunPS(command, 20*time.Minute).Stdout

	c.Expect(strings.Contains(out, "POOL_DONE"), "F44: %s", out)
	c.Logf("F44:\n%s", strings.TrimSpace(out))
	c.Expect(!strings.Contains(out, "LEAK"), "F44: %s", out)
	checkSettled(c, v)
}
