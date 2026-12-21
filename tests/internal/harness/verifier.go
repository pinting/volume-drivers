// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
)

// Verifier enables or resets Driver Verifier on the specified drivers and reboots the VM.
func (e *Env) Verifier(on bool, flags, faults string, drivers ...string) error {
	g := e.VM.Guest
	script := "verifier /reset"
	if on {
		if len(drivers) == 0 {
			return fmt.Errorf("verifier enabled with no target drivers")
		}
		// Must be a single command: /faults alone resets /flags, and vice versa.
		script = "verifier /flags " + flags
		if faults != "" {
			script += " /faults " + faults
		}
		script += " /driver " + strings.Join(drivers, " ")
	}
	if _, err := g.PS(script, 2*time.Minute); err != nil {
		return err
	}
	if err := e.VM.Reboot(15 * time.Minute); err != nil {
		return err
	}
	out := g.Out("verifier /querysettings", 2*time.Minute)
	report.Logf("verifier: %s", report.Head(strings.Join(strings.Fields(out), " "), 300))
	return nil
}

// ResetVerifier turns Driver Verifier off if an earlier run was stopped before it did.
func (e *Env) ResetVerifier() error {
	const key = `HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management`
	if strings.TrimSpace(e.VM.Guest.Out("(Get-ItemProperty '"+key+"').VerifyDrivers", time.Minute)) == "" {
		return nil
	}
	report.Logf("Driver Verifier is still on, from an earlier run: turning it off")
	return e.Verifier(false, "", "")
}

var failedAllocsRE = regexp.MustCompile(`(?i)allocations failed deliberately\s*:\s*(\d+)`)

// WaitFaults waits until Driver Verifier's low-resources simulation fails allocations: it
// starts a minute after the boot.
func (c *Ctx) WaitFaults() { time.Sleep(90 * time.Second) }

// ExpectFaults checks that the low-resources simulation did fail allocations; returns how many.
func (c *Ctx) ExpectFaults() int {
	out := c.PS("verifier /query | Out-String -Width 200", 2*time.Minute).Stdout
	n := 0
	if m := failedAllocsRE.FindStringSubmatch(out); m != nil {
		n, _ = strconv.Atoi(m[1])
	}
	c.Expect(n > 0, "low-resources simulation failed 0 allocations:\n%s", report.Tail(out, 2500))
	return n
}
