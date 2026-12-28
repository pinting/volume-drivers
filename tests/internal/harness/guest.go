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

// flushScript writes out all that is cached of a volume, and fails if that does. Not Write-VolumeCache: Windows' storage
// cmdlets don't know the volumes of WinLUKS, and without -ErrorAction Stop the script goes on as if they had been flushed.
const flushScript = `$flushed = & C:\winluks\btrtest.exe flush %s 2>&1 | Out-String
if ($flushed -notmatch 'FLUSH error=0\b') { throw "flush: $flushed" }`

// RenderPS substitutes {{key}} placeholders in a multi-line PowerShell script template. {{flush}} flushes the volume {{l}}.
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

// RunPS runs a PowerShell script; transport errors abort the test, script exit codes do not.
func (c *Ctx) RunPS(script string, timeout time.Duration) vm.PSResult {
	r, err := c.Guest.RunPS(script, timeout)

	c.Must(err, "PowerShell (%s)", report.Head(strings.TrimSpace(script), 200))

	return r
}

// MustRunPS runs a PowerShell script that must exit 0 and returns its stdout.
func (c *Ctx) MustRunPS(script string, timeout time.Duration) string {
	out, err := c.Guest.MustRunPS(script, timeout)

	c.Must(err, "PowerShell")

	return out
}

// Flush writes out all that is cached of a volume.
func (c *Ctx) Flush(letter string) {
	c.MustRunPS(fmt.Sprintf(flushScript, letter), time.Minute)
}

// Run runs a command line in the guest (PowerShell syntax); returns the last program's exit code, and
// what was printed.
func (c *Ctx) Run(command string, timeout time.Duration) (int, string) {
	code, out, err := c.Guest.Run(command, timeout)

	c.Must(err, "running %s", report.Head(command, 200))

	return code, out
}

// ReadGuestMemory returns the size of the guest's physical memory and the part of it that is free, in MiB
// (memory-pressure tests size their hogs from it, so they work with any).
func (c *Ctx) ReadGuestMemory() (int, int) {
	var total, free int

	out := c.MustRunPS(`$os = Get-CimInstance Win32_OperatingSystem; "$([int]($os.TotalVisibleMemorySize/1024)) $([int]($os.FreePhysicalMemory/1024))"`, time.Minute)
	_, err := fmt.Sscan(out, &total, &free)

	c.Must(err, "the guest's memory: %q", out)

	return total, free
}

// Tool returns the guest path to a deployed test tool binary.
func (c *Ctx) Tool(name string) string {
	return c.Guest.ToolDir + `\` + name
}

// Push copies host files into the guest's tool directory.
func (c *Ctx) Push(paths ...string) {
	c.Must(c.Guest.Push(c.Guest.ToolDir, paths...), "pushing files")
}

// Spawn launches a background command in the guest that goes on by itself.
func (c *Ctx) Spawn(cmd, outFile string) int {
	pid, err := c.Guest.Spawn(fmt.Sprintf("cmd /c %s > %s 2>&1", cmd, outFile))

	c.Must(err, "spawning %s", cmd)

	return pid
}

// Hold starts a program that keeps something open (see vm.Guest.Hold), and returns its pid once it does.
func (c *Ctx) Hold(script string) int {
	pid, err := c.Guest.Hold(script)

	c.Must(err, "keeping something open")

	return pid
}

// HoldFile starts a program that has a file open for reading.
func (c *Ctx) HoldFile(path string) int {
	return c.Hold(`$f = [IO.File]::OpenRead(` + vm.Quote(path) + `)`)
}

// HoldOpen starts a program that has a file open for reading and writing, and shares it; it's made if it isn't there.
func (c *Ctx) HoldOpen(path string) int {
	return c.Hold(vm.OpenShared(path))
}

// WaitPIDs blocks until all given guest PIDs have exited.
func (c *Ctx) WaitPIDs(pids []int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)

	for _, pid := range pids {
		c.Must(c.Guest.WaitExit(pid, max(time.Until(deadline), 0)), "waiting for the programs")
	}
}
