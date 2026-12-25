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

// Guest is a user's session in the guest, through the agent.
type Guest struct {
	m    *Machine
	User string
	pass string
	// ToolDir is where the suite keeps its guest files (winluks.exe, test tools, logs).
	ToolDir string
}

// GuestToolDir is the default ToolDir.
const GuestToolDir = `C:\winluks`

// The administrator of the VM (vm/image/unattend.xml).
const (
	adminUser = "admin"
	adminPass = "KvmTest123!"
)

// As returns a session of another user (a standard user, for access checks).
func (g *Guest) As(user, password string) *Guest {
	return &Guest{m: g.m, User: user, pass: password, ToolDir: g.ToolDir}
}

// PSResult is a finished PowerShell script.
type PSResult = agent.PSResult

// RunPS runs a PowerShell script; an error means it couldn't run or didn't finish in time.
// A zero timeout means ten minutes.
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

// MustRunPS runs a script and fails unless it exits with 0; returns its output.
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

// Run runs a command line, in PowerShell's syntax, and returns the exit code of the last program in
// it and what it printed. The code is -1 if no program ran; PowerShell's errors are in the output then.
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

	if err != nil { // (no program ran)
		code = -1
	}

	return code, out[:found[0]]
}

// ReadOutput runs a script and returns its output (empty on failure; for queries whose absence of
// output is an answer).
func (g *Guest) ReadOutput(script string, timeout time.Duration) string {
	r, _ := g.RunPS(script, timeout)

	return r.Stdout
}

// Quote makes s a single-quoted PowerShell string literal.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// PurgeStandbyList writes out modified pages and drops the Windows standby list so
// cached file objects from recently closed/unplugged volumes release their device refs.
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
