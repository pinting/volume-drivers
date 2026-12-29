// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"os"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:      "L6",
		Name:    "power-cut",
		Run:     testPowerCut,
		Reboots: true,
		Title: "power cut with a volatile disk cache under raw write load: every acknowledged (flushed) epoch survives; the check " +
			"is shown to see the writes the cut dropped",
	})
}

func testPowerCut(c *harness.Ctx) {
	for round, delay := range []time.Duration{20 * time.Second, 45 * time.Second} {
		cutPower(c, round, delay)
	}
}

func cutPower(c *harness.Ctx, round int, delay time.Duration) {
	const payload = 128 * MiB

	what := fmt.Sprintf("power cut %d", round)
	id := fmt.Sprintf("l6r%d", round)
	seed := c.Seed*10 + uint64(round)
	container := c.CreatePatternContainer(id, luks.Default(), payload, seed)

	c.ProtectHeader(container)

	cache := c.CacheDisk(id, container.Path, 4096)
	writer := startAckWriter(c, "l6", openWhole(c, id, container, harness.DiskOpts{Cache: cache}, ""), seed, payload)

	writer.runFor(delay)

	results, err := c.VM.PowerCut([]*nbdcache.Server{cache}, seed, 0.5)

	c.Must(err, "%s", what)

	lost := results[0]

	c.Logf("%s: %v", what, lost)
	c.Expect(lost.Applied+lost.Dropped > 0, "%s found no unflushed writes to lose: %v", what, lost)
	c.Detach(id)
	cache.Stop()

	decrypted := c.Decrypt(container)

	defer os.Remove(decrypted)

	acked := writer.check(what, decrypted)

	if lost.Dropped > 0 {
		// Check that this does notice the writes from the next epoch which were lost in the power cut.
		problems, err := writer.schedule.CheckAfterCrash(decrypted, acked+1, 0)

		c.Must(err, "the control check")
		c.Expect(len(problems) > 0, "control failed: claiming one more acknowledged epoch wasn't detected (the check is blind)")
	}

	c.Logf("%s: %d acknowledged epochs intact", what, acked)
}
