// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/enc"
)

// Result records the outcome of one test instance.
type Result struct {
	Test    string `json:"test"`
	Layer   string `json:"layer"`
	FS      string `json:"fs,omitempty"`
	Enc     string `json:"enc,omitempty"`
	Title   string `json:"title"`
	Status  string `json:"status"` // PASS, FAIL, ERROR
	Seconds int    `json:"seconds"`
	WorkMiB int    `json:"work_mib"` // peak scratch disk usage
	Message string `json:"message,omitempty"`
}

// Options control how a test run executes.
type Options struct {
	KeepGoing bool   // go on after a test failed
	Label     string // suffix appended to instance names (e.g. "+verifier")
}

// runDeferred runs the functions the test registered with Defer, last one first.
func (c *Ctx) runDeferred() (problems []string) {
	for _, fn := range slices.Backward(c.cleanupFns) {
		func() {
			defer func() {
				if r := recover(); r != nil {
					problems = append(problems, fmt.Sprintf("deferred cleanup failed: %v", r))
				}
			}()
			fn()
		}()
	}
	return problems
}

// cleanup restores the VM to an idle state, runs every registered encryption and file
// system driver's leak/log checks, and returns any problems found.
func (c *Ctx) cleanup() []string {
	problems := c.runDeferred()
	if err := c.VM.DetachAll(); err != nil {
		problems = append(problems, "detaching test disks failed: "+err.Error())
	}

	var logs []string
	for _, layer := range enc.All() {
		logText, layerProblems := layer.Cleanup(c.G)
		logs = append(logs, logText)
		for _, p := range layerProblems {
			// Windows' own RAW mounts after mounts that failed for want of memory (see enc.RawOnlyLinger)
			if c.Test.LowResources && strings.HasPrefix(p, enc.RawOnlyLinger) {
				report.Logf("known, Windows' doing under the low-resources simulation: %s", p)
				continue
			}
			problems = append(problems, p)
		}
	}
	for _, drv := range c.Env.drivers() {
		logText, drvProblems := drv.Cleanup(c.G, c.ExpectDriverCorruption)
		logs = append(logs, logText)
		problems = append(problems, drvProblems...)
	}
	logs = slices.DeleteFunc(logs, func(l string) bool { return l == "" })
	_ = os.WriteFile(filepath.Join(c.Env.Work, "driverlog_"+filepath.Base(c.Work)+".txt"), []byte(strings.Join(logs, "\n")+"\n"), 0o644)

	problems = append(problems, c.stopCaches()...)
	for _, p := range c.protected {
		h, err := image.RegionSHA256(p.image, p.off, p.length)
		if err == nil && h != p.hash {
			problems = append(problems, "protected region changed: "+p.desc)
		}
	}
	return problems
}

// stopCaches ends the write-back disks, and says which of them failed on the host's side.
func (c *Ctx) stopCaches() (problems []string) {
	for _, cache := range c.caches {
		cache.Stop()
		if err := cache.Err(); err != nil {
			problems = append(problems, "the test's disk failed, not the drivers: "+err.Error())
		}
	}
	return problems
}

// newDumps returns the crash dumps in the guest that aren't in before.
func (c *Ctx) newDumps(before []string) []string {
	return slices.DeleteFunc(c.Bugchecks(), func(d string) bool { return slices.Contains(before, d) })
}

// failure is what Fatalf, Expect and Must end a test with.
type failure struct {
	msg   string
	isErr bool
}

func (f failure) String() string { return f.msg }

// execute runs the test's function and turns the way it ended into a status and a message.
func (c *Ctx) execute() (status, msg string) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case failure:
			status, msg = "FAIL", r.msg
			if r.isErr {
				status = "ERROR"
			}
		default:
			status, msg = "ERROR", fmt.Sprintf("%v\n%s", r, debug.Stack())
		}
	}()
	c.Test.Run(c)
	return "PASS", ""
}

// settle leaves the VM ready for the next test, whatever this one did to it, and returns what is
// wrong: a VM that hangs, crashes since the test began, what the drivers left behind.
func (c *Ctx) settle(dumpsBefore []string) (problems []string) {
	m, down := c.VM, ""
	if m.Hung() {
		down = "QEMU hung (no QMP response)"
	} else if !c.G.Wait(15 * time.Minute) {
		down = "VM unreachable: " + m.Diagnose("unreachable")
	}
	if down != "" {
		problems = append(problems, down)
		if err := m.Recover(15 * time.Minute); err != nil {
			c.lost = true
			problems = append(problems, "recovering VM: "+err.Error())
			return append(problems, c.stopCaches()...)
		}
	}

	problems = append(problems, c.cleanup()...)
	if fresh := c.newDumps(dumpsBefore); len(fresh) > 0 {
		sort.Strings(fresh)
		analysis := c.G.AnalyzeDump(strings.Fields(fresh[len(fresh)-1])[0])
		problems = append(problems, fmt.Sprintf("BUGCHECK: %v\n%s", fresh, report.Tail(analysis, 4000)))
	}
	if resets := m.OwnResets(); len(resets) > 0 {
		problems = append(problems, "Windows went down by itself during the test, or since the one before: "+strings.Join(resets, "; "))
	}
	return problems
}

func (e *Env) runOne(inst Instance, label string) Result {
	name := inst.Name() + label
	report.Logf("===== %s: %s", name, inst.Test.Title)

	seed := e.Seed + uint64(idNum(inst.Test.ID))*7919
	if !inst.Test.RawBlock {
		seed += 1000003
	}
	c := &Ctx{
		Env:  e,
		Test: inst.Test,
		Enc:  inst.Enc,
		FS:   inst.FS,
		G:    e.VM.Guest,
		Seed: seed,
		Work: filepath.Join(e.Work, "t", safeName(name)),
	}
	e.pruneFailedWork(6 << 30)
	_ = os.RemoveAll(c.Work)
	if err := os.MkdirAll(c.Work, 0o755); err != nil {
		report.Logf("creating %s: %v", c.Work, err)
	}
	peakUsage := watchPeak(c.Work)
	dumpsBefore := c.Bugchecks()

	t0 := time.Now()
	status, msg := c.execute()
	if problems := c.settle(dumpsBefore); len(problems) > 0 {
		if status == "PASS" {
			status = "FAIL"
		}
		msg = strings.TrimSpace(msg + "\n" + strings.Join(problems, "\n"))
	}
	if len(e.VM.BootRecoveries) > 0 {
		msg = strings.TrimSpace(msg + "\nboot recoveries (Windows Boot Manager, not our driver): " + strings.Join(e.VM.BootRecoveries, "; "))
		e.VM.BootRecoveries = nil
	}

	peak := peakUsage()
	workNote := fmt.Sprintf("work peak %.0f MiB", float64(peak)/(1<<20))
	if status == "PASS" {
		_ = os.RemoveAll(c.Work)
	} else {
		workNote += ", kept in " + c.Work
	}
	if f := freeBytes(e.Work); f >= 0 {
		workNote += fmt.Sprintf(", %.1f GiB free", float64(f)/(1<<30))
	}
	dt := time.Since(t0)
	report.Logf("%s", strings.TrimSpace(fmt.Sprintf("===== %s: %s (%.0f s, %s)\n%s", name, status, dt.Seconds(), workNote, msg)))

	r := Result{
		Test:    name,
		Layer:   inst.LayerLabel(),
		Enc:     inst.Enc.Name(),
		Title:   inst.Test.Title,
		Status:  status,
		Seconds: int(dt.Seconds()),
		WorkMiB: int(peak >> 20),
		Message: msg,
	}
	if inst.FS != nil {
		r.FS = inst.FS.Name()
	}
	return r
}

func safeName(s string) string {
	return strings.NewReplacer("[", "_", "]", "", "@", "_", "+", "_").Replace(s)
}

// RunInstances executes instances sequentially, persisting results.json after each one.
func (e *Env) RunInstances(insts []Instance, o Options, prior []Result) []Result {
	results := prior
	for _, inst := range insts {
		r := e.runOne(inst, o.Label)
		results = append(results, r)
		e.saveResults(results)
		if r.Status != "PASS" && !o.KeepGoing {
			break
		}
		if e.lost {
			report.Logf("the VM can't be brought back: stopping")
			break
		}
	}
	return results
}

func (e *Env) saveResults(results []Result) {
	b, _ := json.MarshalIndent(results, "", "  ")
	_ = os.WriteFile(filepath.Join(e.Work, "results.json"), b, 0o644)
}

// Summary logs a tabular summary of all results and returns the count of non-PASS tests.
func Summary(results []Result, started time.Time) int {
	report.Logf("===== summary")
	bad := 0
	for _, r := range results {
		report.Logf("%-24s %-5s %5d s %6d MiB  %s", r.Test, r.Status, r.Seconds, r.WorkMiB, report.Head(r.Title, 120))
	}
	for _, r := range results {
		if r.Status != "PASS" {
			bad++
			if r.Message != "" {
				report.Logf("%s: %s", r.Test, report.Tail(r.Message, 3000))
			}
		}
	}
	report.Logf("%d/%d passed in %.0f min", len(results)-bad, len(results), time.Since(started).Minutes())
	return bad
}
