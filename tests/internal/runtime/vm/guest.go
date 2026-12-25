// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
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
func (g *Guest) Run(command string, timeout time.Duration) (rc int, out string, err error) {
	r, err := g.RunPS(command+"\n\"RC=$LASTEXITCODE\"", timeout)

	if err != nil {
		return -1, r.Stdout, err
	}

	out = strings.ReplaceAll(r.Stdout, "\r", "")
	rc = -1

	if m := exitLine.FindStringSubmatchIndex(out); m != nil {
		if n, err := strconv.Atoi(out[m[2]:m[3]]); err == nil {
			rc = n
		}

		out = out[:m[0]]
	}

	if rc != 0 && strings.TrimSpace(r.Stderr) != "" {
		out += "\n" + r.Stderr
	}

	return rc, strings.TrimSpace(out), nil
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

// WinluksOpts are options of a winluks.exe run.
type WinluksOpts struct {
	Passphrase *string           // piped on stdin (one line)
	Env        map[string]string // environment variables
	Timeout    time.Duration
}

var rcLine = regexp.MustCompile(`WINLUKS_RC=(-?\d+)\s*`)

// Winluks runs winluks.exe with args; returns its exit code and output (stdout and stderr).
func (g *Guest) Winluks(args string, o WinluksOpts) (int, string, error) {
	if o.Timeout == 0 {
		o.Timeout = 10 * time.Minute
	}

	var b strings.Builder

	for k, v := range o.Env {
		fmt.Fprintf(&b, "$env:%s = %s\n", k, Quote(v))
	}

	b.WriteString("[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false\n")

	exe := Quote(g.ToolDir + `\winluks.exe`)

	if o.Passphrase != nil {
		// PowerShell 5.1 pipes to native programs in ASCII unless told otherwise
		b.WriteString("$OutputEncoding = New-Object System.Text.UTF8Encoding $false\n")
		fmt.Fprintf(&b, "$p = %s\n$out = $p | & %s %s 2>&1\n", Quote(*o.Passphrase), exe, args)
	} else {
		fmt.Fprintf(&b, "$out = & %s %s 2>&1\n", exe, args)
	}

	b.WriteString("$rc = $LASTEXITCODE\n$out | ForEach-Object { \"$_\" }\nWrite-Output \"WINLUKS_RC=$rc\"\n")

	r, err := g.RunPS(b.String(), o.Timeout)

	if err != nil {
		return -1, r.Stdout, err
	}

	rc := -1

	if m := rcLine.FindStringSubmatch(r.Stdout); m != nil {
		rc, _ = strconv.Atoi(m[1])
	}

	return rc, rcLine.ReplaceAllString(r.Stdout, ""), nil
}

// Spawn starts a process that goes on by itself; returns its PID, which stays its own until the next boot.
func (g *Guest) Spawn(cmdline string) (int, error) {
	p, err := g.m.agent().Spawn(agent.Run{Command: cmdline, User: g.User, Pass: g.pass})

	if err != nil {
		return 0, fmt.Errorf("starting %s: %w", report.Head(cmdline, 200), err)
	}

	return p.PID, nil
}

// RunInteractive runs a command elevated on the interactive desktop (session 1, the
// logged-on administrator), as a user would. With wait it returns the exit code.
func (g *Guest) RunInteractive(cmdline string, wait bool, timeout time.Duration) (int, error) {
	p, err := g.m.agent().Spawn(agent.Run{Command: "cmd.exe /c " + cmdline, Desktop: true})

	if err != nil || !wait {
		return 0, err
	}

	if p, err = g.m.agent().Process(p.PID, timeout); err == nil && p.Running {
		err = fmt.Errorf("%s didn't finish on the desktop", cmdline)
	}

	return p.Code, err
}

// Kill ends a process that Spawn started, and all that it started.
func (g *Guest) Kill(pid int) {
	_ = g.m.agent().Kill(pid)
}

// Alive reports whether a process that Spawn started still runs.
func (g *Guest) Alive(pid int) bool {
	return g.WaitExit(pid, 0) != nil
}

// WaitExit waits for a process that Spawn started to end. One of an earlier boot has.
func (g *Guest) WaitExit(pid int, limit time.Duration) error {
	p, err := g.m.agent().Process(pid, limit)

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err == nil && p.Running {
		err = fmt.Errorf("process %d still runs after %s", pid, limit)
	}

	return err
}

// Hold starts a program that keeps something open for up to an hour, as the PowerShell statements in script do (which
// have single quotes only), and returns its pid once it does. (.NET Framework's File.Open refuses device paths: raw
// volumes are held with blktest hold.)
func (g *Guest) Hold(script string) (int, error) {
	said := fmt.Sprintf(`%s\held-%d.txt`, g.ToolDir, time.Now().UnixNano())
	pid, err := g.Spawn(fmt.Sprintf(`cmd /c powershell -NoProfile -Command "$ErrorActionPreference = 'Stop'; %s; 'HELD'; Start-Sleep 3600" > %s 2>&1`, script, said))

	if err != nil {
		return 0, err
	}

	var text string

	wait.Until(time.Minute, 100*time.Millisecond, func() bool {
		ended := !g.Alive(pid)
		text = g.ReadText(said)

		return ended || strings.Contains(text, "HELD")
	})

	if !strings.Contains(text, "HELD") {
		g.Kill(pid)

		return 0, fmt.Errorf("%s: %s", script, report.Tail(text, 1000))
	}

	return pid, nil
}

// OpenShared is the statement for Hold that opens a file for reading and writing, and shares it.
func OpenShared(path string) string {
	return `$f = [IO.File]::Open(` + Quote(path) + `, 'OpenOrCreate', 'ReadWrite', 'ReadWrite')`
}

// HashFile hashes a guest file (opened sharing everything, so files in use can be hashed).
func (g *Guest) HashFile(path string) (string, error) {
	r, err := g.RunPS(fmt.Sprintf("$f = [IO.File]::Open(%s, 'Open', 'Read', 'ReadWrite, Delete')\n", Quote(path))+
		"try { $h = [Security.Cryptography.SHA256]::Create().ComputeHash($f); -join ($h | ForEach-Object { $_.ToString('x2') }) }"+
		" finally { $f.Close() }", 10*time.Minute)

	if err != nil {
		return "", err
	}

	if r.Code != 0 {
		return "", fmt.Errorf("hashing %s failed: %s", path, r.Stderr)
	}

	return strings.TrimSpace(r.Stdout), nil
}

// HashTree hashes every file under a guest directory: relative slash path -> sha256.
func (g *Guest) HashTree(root string) (map[string]string, error) {
	r, err := g.RunPS("$root = (Resolve-Path -LiteralPath "+Quote(root)+").ProviderPath.TrimEnd('\\')\n"+
		"Get-ChildItem -LiteralPath $root -Recurse -File -Force | Where-Object { $_.FullName -notlike '*System Volume Information*' -and $_.FullName -notlike '*$RECYCLE.BIN*' } | ForEach-Object {\n"+
		"  $h = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash\n"+
		"  $rel = $_.FullName.Substring($root.Length + 1).Replace('\\', '/')\n"+
		"  Write-Output (\"H \" + $h + \" \" + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($rel)))\n"+
		"}", time.Hour)

	if err != nil {
		return nil, err
	}

	res := map[string]string{}

	for _, line := range strings.Split(r.Stdout, "\n") {
		p := strings.Fields(line)

		if len(p) == 3 && p[0] == "H" {
			name, err := base64.StdEncoding.DecodeString(p[2])

			if err == nil {
				res[string(name)] = strings.ToLower(p[1])
			}
		}
	}

	if r.Code != 0 {
		return res, fmt.Errorf("hashing %s failed: %s", root, r.Stderr)
	}

	return res, nil
}

// WaitDrive waits until a file system answers at a drive letter.
func (g *Guest) WaitDrive(letter string, timeout time.Duration) error {
	return g.waitDrive(letter, timeout, "-not (Test-Path $d)", "no file system at "+letter+":")
}

// WaitDriveGone waits until nothing answers at a drive letter any more.
func (g *Guest) WaitDriveGone(letter string, timeout time.Duration) error {
	return g.waitDrive(letter, timeout, "Test-Path $d", letter+": is still there")
}

func (g *Guest) waitDrive(letter string, timeout time.Duration, waiting, problem string) error {
	r, err := g.RunPS(fmt.Sprintf(`$d = '%s:\'
for ($i = 0; $i -lt %d -and (%[3]s); $i++) { Start-Sleep -Milliseconds 100 }
if (%[3]s) { 'NO' } else { 'YES' }`, letter, int(timeout.Milliseconds()/100), waiting), timeout+5*time.Minute)

	if err != nil {
		return err
	}

	if !strings.Contains(r.Stdout, "YES") {
		return fmt.Errorf("%s after %s", problem, timeout)
	}

	return nil
}

// WaitDisk waits for a disk with the serial number to show up; returns its disk number.
func (g *Guest) WaitDisk(serial string, timeout time.Duration) (int, error) {
	number := 0

	if !wait.Until(timeout, 250*time.Millisecond, func() (found bool) {
		number, found = g.diskNumber(serial)

		return found
	}) {
		return 0, fmt.Errorf("disk %s didn't appear in the guest", serial)
	}

	return number, nil
}

func (g *Guest) diskNumber(serial string) (int, bool) {
	out := g.ReadOutput(fmt.Sprintf("(Get-Disk | Where-Object { $_.SerialNumber -like '*%s*' } | Select-Object -First 1).Number", serial), time.Minute)
	n, err := strconv.Atoi(strings.TrimSpace(out))

	return n, err == nil
}

// WaitDiskGone waits for a disk to disappear.
func (g *Guest) WaitDiskGone(serial string, timeout time.Duration) error {
	gone := wait.Until(timeout, 250*time.Millisecond, func() bool {
		// (an answer, not the lack of one: a guest that doesn't answer still has the disk)
		return strings.TrimSpace(g.ReadOutput(fmt.Sprintf("@(Get-Disk | Where-Object SerialNumber -like '*%s*').Count", serial), time.Minute)) == "0"
	})

	if !gone {
		return fmt.Errorf("disk %s is still there after %s", serial, timeout)
	}

	return nil
}

// EnableWriteCache: Windows turns the device write cache off on USB disks ("quick
// removal"). This sets the "better performance" policy for the disk and restarts it, so
// writes really sit in the (volatile-cache) disk's cache until flushed.
func (g *Guest) EnableWriteCache(serial string) error {
	out, err := g.MustRunPS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$d = Get-PnpDevice -Class DiskDrive -PresentOnly | Where-Object InstanceId -like '*%[1]s*' | Select-Object -First 1
if (-not $d) { throw 'disk not found' }
$k = "HKLM:\SYSTEM\CurrentControlSet\Enum\$($d.InstanceId)\Device Parameters\Disk"
New-Item -Path $k -Force | Out-Null
Set-ItemProperty -Path $k -Name UserWriteCacheSetting -Value 1 -Type DWord
Set-ItemProperty -Path $k -Name CacheIsPowerProtected -Value 0 -Type DWord
pnputil /restart-device $d.InstanceId | Out-Null
$ErrorActionPreference = 'Continue'
for ($i = 0; $i -lt 60; $i++) {   # (the disk is away for a moment)
    Start-Sleep -Milliseconds 500
    $p = Get-PhysicalDisk | Where-Object SerialNumber -like '*%[1]s*' | Get-StorageAdvancedProperty 2>$null
    if ($p.IsDeviceCacheEnabled) { 'CACHE=True'; break }
}`, serial), 2*time.Minute)

	if err == nil && !strings.Contains(out, "CACHE=True") {
		err = errors.New("it stays off")
	}

	if err != nil {
		return fmt.Errorf("enabling the write cache of %s: %w", serial, err)
	}

	return nil
}

const (
	debugger = `C:\wl\dbg\cdb.exe`
	symbols  = `srv*C:\wl\sym*https://msdl.microsoft.com/download/symbols`
	dumpFile = `C:\Windows\MEMORY.DMP`
)

// Handles is the command that lists open handles (Sysinternals), without its arguments.
const Handles = `& C:\wl\dbg\handle64.exe -accepteula -nobanner`

// CrashDump is Machine.CrashDump.
func (g *Guest) CrashDump(commands ...string) (string, error) {
	return g.m.CrashDump(commands...)
}

// Stuck notes that a request in the guest doesn't end, as a test has found out: Responds says so from now on, and whoever
// asks takes a dump, to see who holds what.
func (g *Guest) Stuck() {
	g.m.stuck.Store(true)
}

// AnalyzeDump runs the debugger's !analyze, and more commands, on the dump of the last crash.
func (g *Guest) AnalyzeDump(commands ...string) (string, error) {
	// (Windows makes MEMORY.DMP of what the crash has written during the next start, some of it after the logon)
	r, err := g.RunPS(fmt.Sprintf(`
for ($i = 0; $i -lt 120; $i++) {
    try { [IO.File]::Open('%[1]s', 'Open', 'Read', 'None').Close(); break } catch { Start-Sleep 1 }
}
if ($i -eq 120) { throw "Windows wrote no dump" }
& '%[2]s' -z '%[1]s' -y '%[3]s' -c '%[4]s; q' 2>&1 | Out-String -Width 200`,
		dumpFile, debugger, symbols, strings.ReplaceAll(strings.Join(append([]string{"!analyze -v"}, commands...), "; "), "'", "''")), 15*time.Minute)

	if err == nil && r.Code != 0 && r.Stdout == "" {
		err = errors.New(r.Stderr)
	}

	if _, analysis, ok := strings.Cut(r.Stdout, "Bugcheck Analysis"); ok {
		r.Stdout = analysis
	}

	lines := strings.Split(r.Stdout, "\n")
	lines = slices.DeleteFunc(lines, func(l string) bool { return strings.HasPrefix(l, "NatVis script") })

	return nameOurs(strings.Join(lines, "\n"), g.m.Dist), err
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
