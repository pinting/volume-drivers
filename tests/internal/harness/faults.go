// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"regexp"
	"strconv"
	"time"

	"volume-drivers.test/internal/common/wait"
)

var failedAllocsRE = regexp.MustCompile(`(?i)allocations failed deliberately\s*:\s*(\d+)`)

// WaitFaults waits until Driver Verifier makes allocations fail: it starts a minute after the boot.
func (c *Ctx) WaitFaults() {
	c.Expect(wait.Until(3*time.Minute, 5*time.Second, func() bool { return c.countFaults() > 0 }), "no allocation failed within 3 minutes")
}

// ExpectFaults checks that the low-resources simulation did fail allocations; returns how many.
func (c *Ctx) ExpectFaults() int {
	n := c.countFaults()

	c.Expect(n > 0, "low-resources simulation failed 0 allocations")

	return n
}

func (c *Ctx) countFaults() int {
	out := c.RunPS("verifier /query | Out-String -Width 200", 2*time.Minute).Stdout
	found := failedAllocsRE.FindStringSubmatch(out)

	if found == nil {
		return 0
	}

	n, _ := strconv.Atoi(found[1])

	return n
}
