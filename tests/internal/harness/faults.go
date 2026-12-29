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

// WaitFaults waits until Driver Verifier starts to make allocations fail, which is a minute after
// booting. We don't ask it how many have failed. If there are no programs that look at every
// volume, there might not be any allocations until the test begins.
func (c *Ctx) WaitFaults() {
	started := wait.Until(3*time.Minute, time.Second, func() bool {
		uptime, err := c.VM.GetUptime()

		return err == nil && uptime > 65*time.Second
	})

	c.Expect(started, "the guest doesn't say how long it has been running")
}

// ExpectFaults checks that Driver Verifier did make allocations fail, and returns how many.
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
