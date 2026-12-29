// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/agent"
)

// Guest is a session for a user in the guest, using the agent.
type Guest struct {
	m    *Machine
	User string
	pass string
	// ToolDir is the directory in the guest for our files (winluks.exe, test tools, logs).
	ToolDir string
}

// GuestToolDir is the default ToolDir.
const GuestToolDir = `C:\winluks`

// The administrator account in the VM, see vm/image/unattend.xml.
const (
	adminUser = "admin"
	adminPass = "KvmTest123!"
)

// As returns a session for another user, e.g. a standard user for testing access rights.
func (g *Guest) As(user, password string) *Guest {
	return &Guest{m: g.m, User: user, pass: password, ToolDir: g.ToolDir}
}

// PSResult is the result of a PowerShell script.
type PSResult = agent.PSResult

// RunPS runs a PowerShell script. It returns an error if the script couldn't be run or didn't
// finish in time. A timeout of zero means ten minutes.
func (g *Guest) RunPS(script string, timeout time.Duration) (PSResult, error) {
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}

	r, err := g.m.agent().PowerShell(agent.Run{Script: script, User: g.User, Pass: g.pass, Timeout: timeout})

	if errors.Is(err, agent.ErrStuck) {
		g.m.stuck.Store(true)
	}

	return r, err
}

// MustRunPS runs a script and returns its output. It returns an error if the exit code isn't 0.
func (g *Guest) MustRunPS(script string, timeout time.Duration) (string, error) {
	r, err := g.RunPS(script, timeout)

	if err != nil {
		return r.Stdout, err
	}

	if r.Code != 0 {
		return r.Stdout, fmt.Errorf("PowerShell failed (%d):\n%s\n--- stdout ---\n%s\n--- stderr ---\n%s", r.Code,
			report.Head(script, 3000), report.Tail(r.Stdout, 4000), report.Tail(r.Stderr, 4000))
	}

	return r.Stdout, nil
}

var exitLine = regexp.MustCompile(`(?m)^RC=(-?\d*)\s*\z`)

// Run runs a command using PowerShell syntax. It returns the exit code of the last program and the
// output. If no program was run the exit code is -1, and the output contains PowerShell's errors.
func (g *Guest) Run(command string, timeout time.Duration) (int, string, error) {
	r, err := g.RunPS(command+"\n\"RC=$LASTEXITCODE\"", timeout)

	if err != nil {
		return -1, r.Stdout, err
	}

	code, out := cutExitCode(strings.ReplaceAll(r.Stdout, "\r", ""))

	if code != 0 && strings.TrimSpace(r.Stderr) != "" {
		out += "\n" + r.Stderr
	}

	return code, strings.TrimSpace(out), nil
}

func cutExitCode(out string) (int, string) {
	found := exitLine.FindStringSubmatchIndex(out)

	if found == nil {
		return -1, out
	}

	code, err := strconv.Atoi(out[found[2]:found[3]])

	if err != nil { // no program was run
		code = -1
	}

	return code, out[:found[0]]
}

// ReadOutput runs a script and returns its output, or "" on failure. This is for queries where no
// output is a valid result.
func (g *Guest) ReadOutput(script string, timeout time.Duration) string {
	r, _ := g.RunPS(script, timeout)

	return r.Stdout
}

// Quote converts s to a PowerShell string literal with single quotes.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// PurgeStandbyList writes modified pages and empties Windows' standby list. This way, cached files
// on volumes that have just been closed or unplugged release their references to the device.
func (g *Guest) PurgeStandbyList() {
	const script = `
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class WlPurge {
  [DllImport("ntdll.dll")] public static extern int NtSetSystemInformation(int c, ref int i, int l);
  [DllImport("ntdll.dll")] public static extern int RtlAdjustPrivilege(int p, bool e, bool t, out bool w);
}
'@
$wasOn = $false
[WlPurge]::RtlAdjustPrivilege(13, $true, $false, [ref]$wasOn) | Out-Null
$cmd = 3; [WlPurge]::NtSetSystemInformation(80, [ref]$cmd, 4) | Out-Null
$cmd = 4; [WlPurge]::NtSetSystemInformation(80, [ref]$cmd, 4) | Out-Null
`

	g.ReadOutput(script, 2*time.Minute)
}
