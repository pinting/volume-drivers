// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// settle finds out what state the test has left Windows in and cleans up, whether it passed or not.
// It returns the problems, i.e. a crash with the debugger's analysis, a hang, or anything that the
// drivers have left behind.
func (c *Ctx) settle() []string {
	if err := c.VM.Responds(time.Minute); err != nil {
		c.spoil("Windows went down")

		return append([]string{err.Error()}, c.examineDeadWindows()...)
	}

	problems := c.cleanup()

	if crashes := c.VM.TakeCrashes(); len(crashes) > 0 {
		problems = append(problems, "Windows crashed during the test: "+strings.Join(crashes, "; "))
	}

	return problems
}

// examineDeadWindows gets the debugger's information about a Windows that has crashed or hangs.
// There's nothing left to clean up in the guest, but the test's own cleanup might also concern the
// host.
func (c *Ctx) examineDeadWindows() []string {
	var problems []string

	crashed := len(c.VM.TakeCrashes()) > 0 // each crash is only returned once

	if !crashed && c.VM.Up() == nil {
		problems = append(problems, c.VM.Diagnose("hang"))
	}

	analysis, err := c.analyzeDeadWindows(crashed)

	if err != nil {
		problems = append(problems, "no analysis: "+err.Error())
	}

	c.saveLog("crash", analysis)

	problems = append(problems, report.Tail(analysis, 6000))
	_ = c.runDeferred()
	problems = append(problems, c.stopCaches()...)

	return append(problems, c.findChangedRegions()...)
}

func (c *Ctx) analyzeDeadWindows(crashed bool) (string, error) {
	switch {
	case crashed:
		return c.VM.AnalyzeCrash()
	case c.VM.Up() == nil: // it hangs
		return c.VM.CrashDump("!locks", "!stacks 2")
	default:
		return "", errors.New("no crash to look at")
	}
}

// cleanup unplugs the test's disks and checks whether any of the drivers has left something behind.
func (c *Ctx) cleanup() []string {
	problems := c.runDeferred()

	if err := c.VM.DetachAll(); err != nil {
		problems = append(problems, "failed to detach the test disks: "+err.Error())
	}

	problems = append(problems, c.cleanUpDrivers()...)
	problems = append(problems, c.stopCaches()...)

	return append(problems, c.findChangedRegions()...)
}

func (c *Ctx) cleanUpDrivers() []string {
	var problems, logs []string

	for _, layer := range enc.List() {
		left := layer.Cleanup(c.Guest)
		logs = append(logs, left.Log)
		problems = append(problems, left.Problems...)

		if left.Known == "" {
			continue
		}

		// Windows keeps its own RAW mounts if a mount has failed because of a lack of memory, and also
		// some NTFS volumes.
		if !c.Test.LowResources && !(c.Test.KeepsNTFS && c.FS.Name() == "ntfs") {
			problems = append(problems, left.Known)
		} else {
			c.Logf("allowed here: %s", left.Known)
		}

		c.spoil(left.Known)
	}

	for _, driver := range fs.ListDrivers() {
		log, driverProblems := driver.Cleanup(c.Guest, c.ExpectDriverCorruption)
		logs = append(logs, log)
		problems = append(problems, driverProblems...)
	}

	logs = slices.DeleteFunc(logs, func(log string) bool { return log == "" })

	c.saveLog("driverlog", strings.Join(logs, "\n")+"\n")

	return problems
}

// saveLog writes a file named after the test next to the results of the run, where it doesn't get
// deleted along with the test's directory.
func (c *Ctx) saveLog(kind, text string) {
	path := filepath.Join(c.Env.Work, kind+"_"+filepath.Base(c.Work)+".txt")

	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		report.Logf("failed to write %s: %v", path, err)
	}
}

// runDeferred calls the functions registered with Defer, with the last one first.
func (c *Ctx) runDeferred() []string {
	var problems []string

	for _, fn := range slices.Backward(c.cleanupFns) {
		if problem := runProtected(fn); problem != "" {
			problems = append(problems, problem)
		}
	}

	c.cleanupFns = nil

	return problems
}

// runProtected calls a deferred function. If it fails this returns the error, so that the others
// still get called.
func runProtected(fn func()) (problem string) {
	defer func() {
		if r := recover(); r != nil {
			problem = fmt.Sprintf("deferred cleanup failed: %v", r)
		}
	}()

	fn()

	return ""
}

// stopCaches stops the disks with a write-back cache, and returns those that had an error on the
// host.
func (c *Ctx) stopCaches() []string {
	var problems []string

	for _, cache := range c.caches {
		cache.Stop()

		if err := cache.Err(); err != nil {
			problems = append(problems, "the test's disk failed, not the drivers: "+err.Error())
		}
	}

	return problems
}
