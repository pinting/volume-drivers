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
	register(harness.Test{
		ID:    "L10",
		Name:  "unload",
		Run:   testUnload,
		Title: "driver unload refused while a volume is open, works when idle; the driver reloads and opens again",
	})
}

func testUnload(c *harness.Ctx) {
	container := c.CreateContainer("l10", luks.Default(), 64*MiB, "")

	c.ProtectHeader(container)

	volume := openWhole(c, "l10", container, harness.DiskOpts{}, "")
	code, out := c.Run("sc.exe stop winluks", 0)

	c.Expect(code != 0, "sc stop unloaded the driver with a volume open:\n%s", out)

	code, out = c.Winluks("uninstall", vm.WinluksOpts{})

	c.Expect(code == 4, "uninstall with a volume open: exit code %d, expected 4:\n%s", code, out)
	c.Expect(strings.Contains(c.ReadStatus(), "active"), "the volume went away")
	volume.close(c)
	controlDriver(c, "stop", "STOPPED")
	controlDriver(c, "start", "RUNNING")

	code, out = c.Winluks("version", vm.WinluksOpts{Timeout: time.Minute})

	c.Expect(code == 0 && strings.Contains(out, "self-test passed"), "after reload: %s", out)
	openDevice(c, fmt.Sprintf("disk%d", volume.disk), "").close(c)
}

func controlDriver(c *harness.Ctx, verb, state string) {
	_, said := c.Run("sc.exe "+verb+" winluks", 0)
	var out string
	reached := wait.Until(time.Minute, 200*time.Millisecond, func() bool {
		_, out = c.Run("sc.exe query winluks", 0)

		return strings.Contains(out, state)
	})

	c.Expect(reached, "the idle driver isn't %s after sc %s: %s\n%s", state, verb, said, out)
}
