// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// flushScript flushes a volume and fails if this returns an error. We don't use Write-VolumeCache
// for this. Windows' storage cmdlets don't recognize WinLUKS volumes, and without -ErrorAction Stop
// the script would carry on as if they had been flushed.
const flushScript = `$flushed = & C:\winluks\btrtest.exe flush %s 2>&1 | Out-String
if ($flushed -notmatch 'FLUSH error=0\b') { throw "flush: $flushed" }`

// RenderPS replaces {{key}} in the template of a PowerShell script. {{flush}} flushes the volume
// {{l}}.
func RenderPS(tmpl string, vars map[string]string) string {
	pairs := make([]string, 0, len(vars)*2+2)

	if letter, ok := vars["l"]; ok {
		pairs = append(pairs, "{{flush}}", fmt.Sprintf(flushScript, letter))
	}

	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}

	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// RunPS runs a PowerShell script. The test is aborted if this isn't possible, but not because of
// the script's exit code.
func (c *Ctx) RunPS(script string, timeout time.Duration) vm.PSResult {
	r, err := c.Guest.RunPS(script, timeout)

	c.Must(err, "PowerShell (%s)", report.Head(strings.TrimSpace(script), 200))

	return r
}

// MustRunPS runs a PowerShell script and returns its stdout. The test is aborted if the exit code
// isn't 0.
func (c *Ctx) MustRunPS(script string, timeout time.Duration) string {
	out, err := c.Guest.MustRunPS(script, timeout)

	c.Must(err, "PowerShell")

	return out
}

// Flush flushes a volume.
func (c *Ctx) Flush(letter string) {
	c.MustRunPS(fmt.Sprintf(flushScript, letter), time.Minute)
}

// Run runs a command in the guest, using PowerShell syntax. It returns the last program's exit
// code, and the output.
func (c *Ctx) Run(command string, timeout time.Duration) (int, string) {
	code, out, err := c.Guest.Run(command, timeout)

	c.Must(err, "running %s", report.Head(command, 200))

	return code, out
}

// ReadGuestMemory returns the total and free physical memory of the guest in MiB. Tests for low
// memory use this to decide how much to take up, so that they work with any amount.
func (c *Ctx) ReadGuestMemory() (int, int) {
	var total, free int

	out := c.MustRunPS(`$os = Get-CimInstance Win32_OperatingSystem; "$([int]($os.TotalVisibleMemorySize/1024)) $([int]($os.FreePhysicalMemory/1024))"`, time.Minute)
	_, err := fmt.Sscan(out, &total, &free)

	c.Must(err, "the guest's memory: %q", out)

	return total, free
}

// Tool returns the path of a test program in the guest.
func (c *Ctx) Tool(name string) string {
	return c.Guest.ToolDir + `\` + name
}

// Push copies files to the directory for tools in the guest.
func (c *Ctx) Push(paths ...string) {
	c.Must(c.Guest.Push(c.Guest.ToolDir, paths...), "pushing files")
}

// Spawn starts a command in the background of the guest.
func (c *Ctx) Spawn(cmd, outFile string) int {
	pid, err := c.Guest.Spawn(fmt.Sprintf("cmd /c %s > %s 2>&1", cmd, outFile))

	c.Must(err, "spawning %s", cmd)

	return pid
}

// Hold starts a program that keeps something open, see vm.Guest.Hold. It returns its PID once this
// is the case.
func (c *Ctx) Hold(script string) int {
	pid, err := c.Guest.Hold(script)

	c.Must(err, "keeping something open")

	return pid
}

// HoldFile starts a program that keeps a file open for reading.
func (c *Ctx) HoldFile(path string) int {
	return c.Hold(`$f = [IO.File]::OpenRead(` + vm.Quote(path) + `)`)
}

// HoldOpen starts a program that keeps a file open for reading and writing, while sharing it with
// others. The file is created if it doesn't exist.
func (c *Ctx) HoldOpen(path string) int {
	return c.Hold(vm.OpenShared(path))
}

// WaitPIDs waits until all of these processes in the guest have exited.
func (c *Ctx) WaitPIDs(pids []int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)

	for _, pid := range pids {
		c.Must(c.Guest.WaitExit(pid, max(time.Until(deadline), 0)), "waiting for the programs")
	}
}
