// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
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
	Selection
	KeepGoing bool
	Verifier  bool
	NoDeploy  bool
	Label     string // suffix appended to instance names (e.g. "+verifier")
}

// DefaultWorkDir is the default scratch directory for hot-plugged test disk images,
// logs, and intermediate test outputs (on Linux /tmp is typically a tmpfs).
const DefaultWorkDir = "/tmp/volume-drivers"

// NewEnv initializes shared run state and creates the scratch directory.
// If work is empty, it defaults to DefaultWorkDir.
func NewEnv(root, work string, seed uint64) (*Env, error) {
	if work == "" {
		work = DefaultWorkDir
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, err
	}
	// scratch left by an earlier run (per-test directories, shared caches); the VM overlay
	// in <work>/vm stays
	for _, d := range []string{"t", "shared"} {
		_ = os.RemoveAll(filepath.Join(work, d))
	}
	if err := os.MkdirAll(filepath.Join(work, "shared"), 0o755); err != nil {
		return nil, err
	}
	return &Env{
		Root:  root,
		Work:  work,
		VM:    vm.New(filepath.Join(root, "vm"), work),
		Seed:  seed,
		cache: map[string]any{},
	}, nil
}

// WorkBacking returns a human-readable description of whether path is backed by RAM
// (tmpfs/ramfs) or persistent disk storage.
func WorkBacking(path string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return "unknown"
	}
	const (
		tmpfsMagic = 0x01021994
		ramfsMagic = 0x858458f6
	)
	totalGiB := float64(st.Blocks) * float64(st.Bsize) / (1 << 30)
	availGiB := float64(st.Bavail) * float64(st.Bsize) / (1 << 30)
	switch st.Type {
	case tmpfsMagic:
		return fmt.Sprintf("RAM (tmpfs, %.1f GiB free / %.1f GiB total)", availGiB, totalGiB)
	case ramfsMagic:
		return "RAM (ramfs)"
	default:
		return fmt.Sprintf("disk (%.1f GiB free)", availGiB)
	}
}

// DiskUsage returns the bytes allocated under path (sparse files count only what they hold).
func DiskUsage(path string) int64 {
	var total int64
	_ = filepath.Walk(path, func(_ string, fi os.FileInfo, err error) error {
		if err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				total += st.Blocks * 512
			}
		}
		return nil
	})
	return total
}

func freeBytes(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

// pruneFailedWork removes the scratch directories kept from failed tests, oldest first,
// while the work file system has less than minFree bytes free.
func (e *Env) pruneFailedWork(minFree int64) {
	dirs, _ := os.ReadDir(filepath.Join(e.Work, "t"))
	sort.Slice(dirs, func(i, j int) bool {
		a, _ := dirs[i].Info()
		b, _ := dirs[j].Info()
		return a != nil && b != nil && a.ModTime().Before(b.ModTime())
	})
	for _, d := range dirs {
		if f := freeBytes(e.Work); f < 0 || f >= minFree {
			return
		}
		p := filepath.Join(e.Work, "t", d.Name())
		report.Logf("work: removing %s (kept from a failed test) to free space", p)
		_ = os.RemoveAll(p)
	}
}

// peakWatch samples the disk usage of dir every few seconds until stop is closed and
// returns the largest value seen.
func peakWatch(dir string, stop <-chan struct{}) <-chan int64 {
	res := make(chan int64, 1)
	go func() {
		peak := DiskUsage(dir)
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				res <- max(peak, DiskUsage(dir))
				return
			case <-t.C:
				peak = max(peak, DiskUsage(dir))
			}
		}
	}()
	return res
}

// cleanup restores the VM to an idle state, runs every registered encryption and file
// system driver's leak/log checks, and returns any problems found.
func (c *Ctx) cleanup() []string {
	var problems []string
	for i := len(c.cleanupFns) - 1; i >= 0; i-- {
		func() {
			defer func() {
				if r := recover(); r != nil {
					problems = append(problems, fmt.Sprintf("deferred cleanup panicked: %v", r))
				}
			}()
			c.cleanupFns[i]()
		}()
	}

	if err := c.VM.DetachAll(); err != nil {
		problems = append(problems, "detaching test disks failed: "+err.Error())
	}

	var logs strings.Builder
	for _, layer := range enc.All() {
		logText, layerProblems := layer.Cleanup(c.G, c.FS)
		if logText != "" {
			logs.WriteString(logText)
			logs.WriteString("\n")
		}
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
		if logText != "" {
			logs.WriteString(logText)
			logs.WriteString("\n")
		}
		problems = append(problems, drvProblems...)
	}
	c.driverLog = logs.String()

	for _, cache := range c.caches {
		cache.Stop()
	}
	for _, p := range c.protected {
		h, err := image.RegionSHA256(p.image, p.off, p.length)
		if err == nil && h != p.hash {
			problems = append(problems, "protected region changed: "+p.desc)
		}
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
	stopPeak := make(chan struct{})
	peakRes := peakWatch(c.Work, stopPeak)

	dumpsBefore := map[string]bool{}
	for _, d := range c.Bugchecks() {
		dumpsBefore[d] = true
	}

	t0 := time.Now()
	status, msg := "PASS", ""
	func() {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if f, ok := r.(failure); ok {
				status, msg = "FAIL", f.msg
				if f.isErr {
					status = "ERROR"
				}
				return
			}
			status, msg = "ERROR", fmt.Sprintf("%v\n%s", r, debug.Stack())
		}()
		inst.Test.Run(c)
	}()

	var problems []string
	vmOK := true
	switch {
	case e.VM.Hung():
		problems = append(problems, "QEMU hung (no QMP response)")
		vmOK = false
	case !e.VM.Guest.Wait(15 * time.Minute):
		problems = append(problems, "VM unreachable: "+e.VM.Diagnose("unreachable"))
		vmOK = false
	}

	if !vmOK {
		if err := e.VM.Recover(15 * time.Minute); err != nil {
			problems = append(problems, "recovering VM: "+err.Error())
		}
	} else {
		problems = append(problems, c.cleanup()...)
		var freshDumps []string
		for _, d := range c.Bugchecks() {
			if !dumpsBefore[d] {
				freshDumps = append(freshDumps, d)
			}
		}
		if len(freshDumps) > 0 {
			sort.Strings(freshDumps)
			analysis := e.VM.Guest.AnalyzeDump(strings.Fields(freshDumps[len(freshDumps)-1])[0])
			problems = append(problems, fmt.Sprintf("BUGCHECK: %v\n%s", freshDumps, report.Tail(analysis, 4000)))
		}
		_ = os.WriteFile(filepath.Join(e.Work, "driverlog_"+safeName(name)+".txt"), []byte(c.driverLog), 0o644)
	}

	if len(problems) > 0 {
		if status == "PASS" {
			status = "FAIL"
		}
		msg = strings.TrimSpace(msg + "\n" + strings.Join(problems, "\n"))
	}
	if len(e.VM.BootRecoveries) > 0 {
		msg = strings.TrimSpace(msg + "\nboot recoveries (Windows Boot Manager, not our driver): " + strings.Join(e.VM.BootRecoveries, "; "))
		e.VM.BootRecoveries = nil
	}

	close(stopPeak)
	peak := <-peakRes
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
	summaryLine := fmt.Sprintf("===== %s: %s (%.0f s, %s)", name, status, dt.Seconds(), workNote)
	if msg != "" {
		summaryLine += "\n" + msg
	}
	report.Logf("%s", summaryLine)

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
	}
	return results
}

func (e *Env) saveResults(results []Result) {
	b, _ := json.MarshalIndent(results, "", "  ")
	_ = os.WriteFile(filepath.Join(e.Work, "results.json"), b, 0o644)
}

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
