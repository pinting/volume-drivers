// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{ID: "L10", Name: "unload", Run: unload,
		Title: "driver unload refused while a volume is open, works when idle; the driver reloads and opens again"})
}

func unload(c *harness.Ctx) {
	ct := c.CreateContainer("l10", luks.Default(), 64*MiB, "")

	c.ProtectHeader(ct)

	n := c.Attach("l10", ct.Path, harness.DiskOpts{})
	vol := c.Open(fmt.Sprintf("disk%d", n), pw, "--no-letter").Volume
	rc, out := c.Run(`sc.exe stop winluks`, 0)

	c.Expect(rc != 0, "sc stop unloaded the driver with a volume open:\n%s", out)

	rc, out = c.Winluks("uninstall", vm.WinluksOpts{})

	c.Expect(rc == 4, "uninstall with a volume open: exit code %d, expected 4:\n%s", rc, out)
	c.Expect(strings.Contains(c.ReadStatus(), "active"), "the volume went away")
	c.Close(fmt.Sprint(vol))

	for _, s := range []struct{ verb, state string }{{"stop", "STOPPED"}, {"start", "RUNNING"}} {
		_, said := c.Run("sc.exe "+s.verb+" winluks", 0)
		there := wait.Until(time.Minute, 200*time.Millisecond, func() bool {
			_, out = c.Run("sc.exe query winluks", 0)

			return strings.Contains(out, s.state)
		})

		c.Expect(there, "the idle driver isn't %s after sc %s: %s\n%s", s.state, s.verb, said, out)
	}

	rc, out = c.Winluks("version", vm.WinluksOpts{Timeout: time.Minute})

	c.Expect(rc == 0 && strings.Contains(out, "self-test passed"), "after reload: %s", out)
	c.Open(fmt.Sprintf("disk%d", n), pw, "--no-letter")
	c.Close("--all")
}
