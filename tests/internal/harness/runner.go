// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
)

// Options control how a test run executes.
type Options struct {
	KeepGoing bool   // go on after a test failed
	Label     string // suffix appended to instance names (e.g. "+verifier")
}

// RunInstances executes instances sequentially, persisting results.json after each one.
func (e *Env) RunInstances(insts []Instance, o Options, prior []Result) ([]Result, error) {
	results := prior

	if len(insts) == 0 {
		return results, nil
	}

	// (without Windows or the drivers there's no need to try them all)
	if err := e.Use(e.getProfile(insts[0].Test)); err != nil {
		return results, err
	}

	for _, inst := range insts {
		e.pruneFailedWork(minWork)

		if err := e.checkHost(); err != nil {
			e.Stopped = err

			report.Logf("stopping: %v", err)

			break
		}

		result := e.runOne(inst, o.Label)
		results = append(results, result)

		e.saveResults(results)

		if result.Status != statusPass && !o.KeepGoing {
			break
		}
	}

	return results, nil
}

// failure is what Fatalf, Expect and Must end a test with.
type failure struct {
	message string
	isErr   bool // the harness or its setup is at fault, not what is tested
}

func (f failure) String() string {
	return f.message
}

// execute runs the test's function and turns the way it ended into a status and a message.
func (c *Ctx) execute() (status, message string) {
	defer func() {
		if r := recover(); r != nil {
			status, message = describePanic(r)
		}
	}()

	c.Test.Run(c)

	return statusPass, ""
}

func describePanic(r any) (string, string) {
	f, ok := r.(failure)

	if !ok {
		return statusError, fmt.Sprintf("%v\n%s", r, debug.Stack())
	}

	if f.isErr {
		return statusError, f.message
	}

	return statusFail, f.message
}

// prepareWindows gives the test a Windows that is as it needs it.
func (e *Env) prepareWindows(t *Test) error {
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

	if p := e.getProfile(t); !reflect.DeepEqual(p, e.current) {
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

// createCtx makes what a test gets, with an empty directory for its files.
func (e *Env) createCtx(inst Instance, name string) *Ctx {
	seed := e.Seed + uint64(parseIDNumber(inst.Test.ID))*7919

	if !inst.Test.RawBlock {
		seed += 1000003
	}

	c := &Ctx{
		Env:   e,
		Test:  inst.Test,
		Enc:   inst.Enc,
		FS:    inst.FS,
		Guest: e.VM.Guest,
		Seed:  seed,
		Work:  filepath.Join(e.Work, "t", safeName(name)),
	}

	_ = os.RemoveAll(c.Work)

	if err := os.MkdirAll(c.Work, 0o755); err != nil {
		report.Logf("creating %s: %v", c.Work, err)
	}

	return c
}

// runOne runs a test in a Windows that suits it, cleans up after it and logs how it went.
func (e *Env) runOne(inst Instance, label string) Result {
	name := inst.Name() + label

	report.Logf("===== %s: %s", name, inst.Test.Title)

	c := e.createCtx(inst, name)
	started, writtenBefore := time.Now(), countWritten()
	peakUsage := e.watchUsage(c.Work)
	status, message := e.runInWindows(c)

	if e.interrupted.Load() {
		select {} // the process is about to exit
	}

	peak := peakUsage()
	result := Result{
		Test:    name,
		Layer:   inst.LayerLabel(),
		Enc:     inst.Enc.Name(),
		Title:   inst.Test.Title,
		Status:  status,
		Seconds: int(time.Since(started).Seconds()),
		WorkMiB: int(peak.work >> 20),
		Message: message,
	}

	if inst.FS != nil {
		result.FS = inst.FS.Name()
	}

	note := describeUsage(peak, countWritten()-writtenBefore)

	if status == statusPass {
		_ = os.RemoveAll(c.Work)
	} else {
		note += ", test disks kept in " + c.Work
	}

	e.spoilAfter(inst.Test, status)

	report.Logf("%s", strings.TrimSpace(fmt.Sprintf("===== %s: %s (%d s, %s)\n%s", name, status, result.Seconds, note, message)))

	return result
}

// runInWindows returns how the test ended and all that went wrong, in it or after it.
func (e *Env) runInWindows(c *Ctx) (string, string) {
	status, message := statusError, ""

	if err := e.prepareWindows(c.Test); err != nil {
		message = "starting the VM: " + err.Error()

		e.spoil(message)
	} else {
		status, message = c.execute()
	}

	problems := c.settle()

	if len(problems) > 0 && status == statusPass {
		status = statusFail
	}

	problems = append(problems, e.VM.Events...)
	e.VM.Events = nil

	return status, strings.TrimSpace(message + "\n" + strings.Join(problems, "\n"))
}

// spoilAfter decides whether the next test can have the same Windows.
func (e *Env) spoilAfter(test *Test, status string) {
	switch {
	case status != statusPass:
		e.spoil("the last test failed")
	case test.Reboots:
		e.spoil("the last test changed Windows")
	case !e.OneWindows:
		e.spoil("each test gets its own")
	}
}

func describeUsage(peak usage, writtenToSSD int64) string {
	text := fmt.Sprintf("%d MiB of test disks, %d MiB on C:", peak.work>>20, peak.top>>20)

	if writtenToSSD > 256<<20 {
		text += fmt.Sprintf(", %d MiB written to the host's SSDs", writtenToSSD>>20)
	}

	return text
}

func safeName(name string) string {
	return strings.NewReplacer("[", "_", "]", "", "@", "_", "+", "_").Replace(name)
}
