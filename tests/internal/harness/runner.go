// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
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

// cleanup unplugs the test's disks and has every driver checked for what it left behind.
func (c *Ctx) cleanup() []string {
	problems := c.runDeferred()

	if err := c.VM.DetachAll(); err != nil {
		problems = append(problems, "detaching test disks failed: "+err.Error())
	}

	var logs []string

	for _, layer := range enc.All() {
		left := layer.Cleanup(c.G)
		logs = append(logs, left.Log)
		problems = append(problems, left.Problems...)

		if left.Known != "" {
			// (Windows' own RAW mounts, after mounts that failed for want of memory)
			if !c.Test.LowResources {
				problems = append(problems, left.Known)
			}

			c.spoil(left.Known)
		}
	}

	for _, drv := range fs.Drivers() {
		logText, drvProblems := drv.Cleanup(c.G, c.ExpectDriverCorruption)
		logs = append(logs, logText)
		problems = append(problems, drvProblems...)
	}

	logs = slices.DeleteFunc(logs, func(l string) bool { return l == "" })
	_ = os.WriteFile(filepath.Join(c.Env.Work, "driverlog_"+filepath.Base(c.Work)+".txt"), []byte(strings.Join(logs, "\n")+"\n"), 0o644)

	problems = append(problems, c.stopCaches()...)

	for _, p := range c.protected {
		h, err := image.RegionSHA256(p.image, p.off, p.length)

		switch {
		case err != nil: // (images are removed with DoneWith, which checks them first)
			problems = append(problems, fmt.Sprintf("protected region of %s: %v", p.desc, err))
		case h != p.hash:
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

// failure is what Fatalf, Expect and Must end a test with.
type failure struct {
	msg   string
	isErr bool
}

func (f failure) String() string {
	return f.msg
}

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

// settle finds out what the test, however it ended, did to Windows, and cleans up. It returns what is wrong: a
// crash, with the debugger's analysis; a hang; what the drivers left behind.
func (c *Ctx) settle() (problems []string) {
	m := c.VM

	if err := m.Responds(time.Minute); err != nil {
		c.spoil("Windows went down")

		problems = append(problems, err.Error())
		var analysis string

		if len(m.Crashes()) > 0 {
			analysis, err = m.Autopsy()
		} else if m.Up() == nil { // it hangs
			problems = append(problems, m.Diagnose("hang"))
			analysis, err = m.CrashDump("!locks", "!stacks 2")
		} else {
			err = errors.New("no crash to look at")
		}

		if err != nil {
			problems = append(problems, "no analysis: "+err.Error())
		}

		problems = append(problems, report.Tail(analysis, 6000))
		_ = os.WriteFile(filepath.Join(c.Env.Work, "crash_"+filepath.Base(c.Work)+".txt"), []byte(analysis), 0o644)
		_ = c.runDeferred() // (for what they do on the host: in the guest there's nothing to clean up any more)

		return append(problems, c.stopCaches()...)
	}

	problems = c.cleanup()

	if crashes := m.Crashes(); len(crashes) > 0 {
		problems = append(problems, "Windows crashed during the test: "+strings.Join(crashes, "; "))
	}

	return problems
}

// ready gives the test a Windows that is as it needs it.
func (e *Env) ready(t *Test) error {
	memory := max(t.Memory, DefaultMemory)

	switch top := e.VM.Written(); {
	case e.VM.Memory != memory:
		e.VM.Memory = memory

		e.spoil(fmt.Sprintf("this test needs %d MiB of memory", memory))
	case top > maxTop:
		e.spoil(fmt.Sprintf("%d MiB were written to C:", top>>20))
	case e.VM.Up() != nil:
		e.spoil(e.VM.Up().Error())
	}

	if p := e.profileOf(t); !reflect.DeepEqual(p, e.current) {
		return e.Use(p)
	}

	if e.dirty == "" {
		return nil
	}

	if e.OneWindows {
		report.Logf("VM: a new Windows (%s)", e.dirty)
	}

	if err := e.VM.Fresh(); err != nil {
		return err
	}

	e.dirty = ""

	return nil
}

// newCtx makes what a test gets, with an empty directory for its files.
func (e *Env) newCtx(inst Instance, name string) *Ctx {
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

	e.pruneFailedWork(minWork)

	_ = os.RemoveAll(c.Work)

	if err := os.MkdirAll(c.Work, 0o755); err != nil {
		report.Logf("creating %s: %v", c.Work, err)
	}

	return c
}

func (e *Env) runOne(inst Instance, label string) Result {
	name := inst.Name() + label

	report.Logf("===== %s: %s", name, inst.Test.Title)

	c := e.newCtx(inst, name)
	t0, before := time.Now(), written()
	status, msg := "ERROR", ""
	peakUsage := e.watchUsage(c.Work)

	if err := e.ready(inst.Test); err != nil {
		msg = "starting the VM: " + err.Error()

		e.spoil(msg)
	} else {
		status, msg = c.execute()
	}

	if problems := c.settle(); len(problems) > 0 {
		if status == "PASS" {
			status = "FAIL"
		}

		msg = strings.TrimSpace(msg + "\n" + strings.Join(problems, "\n"))
	}

	if len(e.VM.Events) > 0 {
		msg = strings.TrimSpace(msg + "\n" + strings.Join(e.VM.Events, "\n"))
		e.VM.Events = nil
	}

	peak := peakUsage()
	note := fmt.Sprintf("%.0f MiB of test disks", float64(peak.work)/(1<<20))

	if status == "PASS" {
		_ = os.RemoveAll(c.Work)
	} else {
		note += " kept in " + c.Work
	}

	note += fmt.Sprintf(", %d MiB on C:", peak.top>>20)

	if n := written() - before; n > 256<<20 {
		note += fmt.Sprintf(", %d MiB written to the host's SSDs", n>>20)
	}

	switch {
	case status != "PASS":
		e.spoil("the last test failed")
	case inst.Test.Reboots:
		e.spoil("the last test changed Windows")
	case !e.OneWindows:
		e.spoil("each test gets its own")
	}

	dt := time.Since(t0)

	report.Logf("%s", strings.TrimSpace(fmt.Sprintf("===== %s: %s (%.0f s, %s)\n%s", name, status, dt.Seconds(), note, msg)))

	r := Result{
		Test:    name,
		Layer:   inst.LayerLabel(),
		Enc:     inst.Enc.Name(),
		Title:   inst.Test.Title,
		Status:  status,
		Seconds: int(dt.Seconds()),
		WorkMiB: int(peak.work >> 20),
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
func (e *Env) RunInstances(insts []Instance, o Options, prior []Result) ([]Result, error) {
	results := prior

	if len(insts) == 0 {
		return results, nil
	}

	// (without Windows or the drivers there's no need to try them all)
	if err := e.Use(e.profileOf(insts[0].Test)); err != nil {
		return results, err
	}

	for _, inst := range insts {
		if err := e.checkHost(); err != nil {
			e.Stopped = err

			report.Logf("stopping: %v", err)

			break
		}

		r := e.runOne(inst, o.Label)
		results = append(results, r)

		e.saveResults(results)

		if r.Status != "PASS" && !o.KeepGoing {
			break
		}
	}

	return results, nil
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
