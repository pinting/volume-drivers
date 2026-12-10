// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{ID: "L10", Name: "unload", Run: unload,
		Title: "PnP bus unload refused while a volume is open, works when idle; re-enabling reloads the driver and opens again"})
}

const findWinLuksDev = `$dev = Get-PnpDevice | Where-Object { $_.InstanceId -like 'ROOT\WINLUKS\*' } | Select-Object -First 1; if (-not $dev) { throw 'ROOT\WINLUKS devnode not found' }`

func unload(c *harness.Ctx) {
	ct := c.Container("l10", luks.Default(), 64*MiB, "")
	c.ProtectHeader(ct)
	n := c.Attach("l10", ct.Path, harness.DiskOpts{})
	vol := c.Open(fmt.Sprintf("disk%d", n), pw, "--no-letter").Volume

	// With a volume open, sc stop and winluks uninstall must refuse while keeping the volume active.
	out := c.PS(`sc.exe stop winluks; "RC=$LASTEXITCODE"`, 0).Stdout
	c.Expect(!strings.Contains(out, "RC=0"), "sc stop unloaded the PnP bus driver with a volume open:\n%s", out)
	rc, out := c.Winluks("uninstall", vm.WinluksOpts{})
	c.Expect(rc == 4, "uninstall with a volume open: exit code %d, expected 4:\n%s", rc, out)
	c.Expect(strings.Contains(c.Status(), "active"), "the volume went away")

	// After closing the volume, disabling the PnP bus unloads winluks.sys cleanly.
	c.Close(fmt.Sprint(vol))
	out = c.PS(findWinLuksDev+`; pnputil /disable-device $dev.InstanceId 2>&1; Start-Sleep 2; sc.exe query winluks`, 0).Stdout
	c.Expect(strings.Contains(out, "STOPPED"), "the idle PnP bus driver didn't stop when disabled:\n%s", out)

	// Re-enabling the PnP bus reloads winluks.sys, passes self-test, and opens again.
	out = c.PS(findWinLuksDev+`; pnputil /enable-device $dev.InstanceId 2>&1; Start-Sleep 2; sc.exe query winluks`, 0).Stdout
	c.Expect(strings.Contains(out, "RUNNING"), "re-enabling the PnP bus didn't start the driver:\n%s", out)
	rc, out = c.Winluks("version", vm.WinluksOpts{Timeout: time.Minute})
	c.Expect(rc == 0 && strings.Contains(out, "self-test passed"), "after reload: %s", out)
	c.Open(fmt.Sprintf("disk%d", n), pw, "--no-letter")
	c.Close("--all")
}
