// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"strings"
	"time"
)

// Windows' power settings, for the tests of hibernation and fast startup.

const powerKey = `HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Power`

// SetHibernation switches hibernation on or off (off, fast startup is off too).
func (c *Ctx) SetHibernation(on bool) {
	c.MustRunPS("powercfg /hibernate "+map[bool]string{true: "on", false: "off"}[on], 5*time.Minute)
}

// SetFastStartup switches fast startup on or off: with it a "shut down" hibernates the kernel.
func (c *Ctx) SetFastStartup(on bool) {
	c.MustRunPS(fmt.Sprintf("Set-ItemProperty -LiteralPath '%s' -Name HiberbootEnabled -Type DWord -Value %d",
		powerKey, map[bool]int{true: 1}[on]), 2*time.Minute)
}

// RequireHibernation fails the test if the VM offers no hibernation, and puts the power settings back
// at its end. Hibernation is off afterwards. s3: the VM can sleep (S3) too.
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

// ReadBootTime says when Windows booted: the same after it resumed from a hibernation.
func (c *Ctx) ReadBootTime() string {
	return strings.TrimSpace(c.RunPS("(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToString('o')", 0).Stdout)
}
