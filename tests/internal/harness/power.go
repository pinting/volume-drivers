// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"strings"
	"time"
)

// Windows' power settings, for testing hibernation and fast startup.

const powerKey = `HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Power`

// SetHibernation enables or disables hibernation. Disabling it also disables fast startup.
func (c *Ctx) SetHibernation(on bool) {
	c.MustRunPS("powercfg /hibernate "+map[bool]string{true: "on", false: "off"}[on], 5*time.Minute)
}

// SetFastStartup enables or disables fast startup, which makes shutting down hibernate the kernel.
func (c *Ctx) SetFastStartup(on bool) {
	c.MustRunPS(fmt.Sprintf("Set-ItemProperty -LiteralPath '%s' -Name HiberbootEnabled -Type DWord -Value %d",
		powerKey, map[bool]int{true: 1}[on]), 2*time.Minute)
}

// RequireHibernation fails the test if the VM doesn't support hibernation. It disables hibernation,
// and restores the power settings at the end of the test. s3 is whether the VM also supports sleep
// (S3).
func (c *Ctx) RequireHibernation() (s3 bool) {
	fast := strings.TrimSpace(c.RunPS(fmt.Sprintf("(Get-ItemProperty -LiteralPath '%s').HiberbootEnabled", powerKey), 0).Stdout) != "0"

	c.Defer(func() {
		c.SetHibernation(false)
		c.SetFastStartup(fast)
	})

	out := c.RunPS("powercfg /hibernate on 2>&1 | Out-String; powercfg /a 2>&1 | Out-String -Width 200", 5*time.Minute).Stdout
	offered, _, _ := strings.Cut(out, "not available")

	c.Expect(strings.Contains(offered, "Hibernate"), "the VM offers no hibernation (make start enables S4 in QEMU):\n%s", out)
	c.SetHibernation(false)

	return strings.Contains(offered, "Standby (S3)")
}

// ReadBootTime returns when Windows was booted. This doesn't change when resuming from hibernation.
func (c *Ctx) ReadBootTime() string {
	return strings.TrimSpace(c.RunPS("(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToString('o')", 0).Stdout)
}
