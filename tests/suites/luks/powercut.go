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
	register(harness.Test{ID: "L6", Name: "power-cut", Run: powerCut, Reboots: true,
		Title: "power cut with a volatile disk cache under raw write load: every acknowledged (flushed) epoch survives; the check " +
			"is shown to see the writes the cut dropped"})
}

func powerCut(c *harness.Ctx) {
	const payload = 128 * MiB

	for rnd, delay := range []time.Duration{20 * time.Second, 45 * time.Second} {
		seed := c.Seed*10 + uint64(rnd)
		id := fmt.Sprintf("l6r%d", rnd)
		ct := c.CreatePatternContainer(id, luks.Default(), payload, seed)

		c.ProtectHeader(ct)

		cd := c.CacheDisk(id, ct.Path, 4096)
		n := c.Attach(id, ct.Path, harness.DiskOpts{Cache: cd})
		vol := c.Open(fmt.Sprintf("disk%d", n), pw, "--no-letter").Volume
		w := startAckWriter(c, "l6", vol, seed, payload)

		w.runFor(delay)

		res, err := c.VM.PowerCut([]*nbdcache.Server{cd}, seed, 0.5)

		c.Must(err, "power cut")
		c.Logf("power cut %d: %v", rnd, res)
		c.Expect(res[0].Applied+res[0].Dropped > 0, "power cut %d found no unflushed writes to lose: %v", rnd, res)
		c.Detach(id)
		cd.Stop()

		out := c.Decrypt(ct)
		acked := w.verify(fmt.Sprintf("power cut %d", rnd), out)

		if res[0].Dropped > 0 {
			// control: the check must notice the writes the cut dropped from the next epoch
			control, err := w.schedule.CheckAfterCrash(out, acked+1, 0)

			c.Must(err, "the control check")
			c.Expect(len(control) > 0, "control failed: claiming one more acknowledged epoch wasn't detected (the check is blind)")
		}

		os.Remove(out)
		c.Logf("power cut %d: %d acknowledged epochs intact", rnd, acked)
	}
}
