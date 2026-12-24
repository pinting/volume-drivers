// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package vm drives the Windows 11 test VM (vm/): QEMU's lifecycle through the
// Makefile and QMP, hot-plugged test disks, power events (power cuts, sleep, hibernation),
// and the guest through WinRM.
package vm

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/qmp"
)

// Machine is the VM: QEMU, its test disks and the guest.
type Machine struct {
	Dir   string // vm
	Work  string // where screenshots and RAM dumps go
	Guest *Guest // the administrator's session

	disks          map[string]*Disk // attached test disks, plugged back in after a power cut
	BootRecoveries []string         // what WaitBoot had to do (the harness reports it)

	cuts          int   // times Windows was stopped the hard way from here, since OwnResets last counted
	lastUnclean   int64 // the last unclean boot that OwnResets has seen (its event's record)
	countsUnclean bool
}

// New describes the VM in dir.
func New(dir, work string) *Machine {
	m := &Machine{Dir: dir, Work: work, disks: map[string]*Disk{}}
	m.Guest = NewGuest(m, "admin", "KvmTest123!")
	return m
}

func (m *Machine) qmpSock() string { return filepath.Join(m.Dir, "qmp.sock") }

// qemuLog is where the Makefile's start target puts QEMU's log: next to the VM's overlay.
func qemuLog() string {
	work := os.Getenv("TEST_WORK")
	if work == "" {
		work = "/tmp/volume-drivers"
	}
	return filepath.Join(work, "vm", "qemu.log")
}

// QMP runs one QMP command and decodes its result into out (may be nil).
func (m *Machine) QMP(name string, args qmp.Args, out any) error {
	return qmp.Call(m.qmpSock(), name, args, out)
}

// make runs a target of the Makefile next to the VM directory (start, stop).
func (m *Machine) make(target string, env ...string) error {
	cmd := exec.Command("make", "-s", "-C", filepath.Dir(m.Dir), target)
	cmd.Env = append(append(os.Environ(), "MAKEFLAGS="), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("make %s: %v: %s", target, err, report.Tail(string(out), 2000))
	}
	return nil
}

func (m *Machine) pid() int {
	b, err := os.ReadFile(filepath.Join(m.Dir, "qemu.pid"))
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return p
}

// Running reports whether QEMU runs.
func (m *Machine) Running() bool {
	p := m.pid()
	return p > 0 && syscall.Kill(p, 0) == nil
}

// Start starts QEMU if needed and waits for WinRM.
func (m *Machine) Start() error {
	if !m.Running() {
		if err := m.make("start"); err != nil {
			return err
		}
	}
	if !m.Guest.Wait(15 * time.Minute) {
		return fmt.Errorf("WinRM didn't come up")
	}
	return nil
}

// Stop shuts the VM down cleanly.
func (m *Machine) Stop() {
	_ = m.make("stop")
	m.disks = map[string]*Disk{}
}

// Status is QEMU's run state ("running", "shutdown", "suspended", ...; "?" if unreachable).
func (m *Machine) Status() string {
	var st struct {
		Status string `json:"status"`
	}
	if m.QMP("query-status", nil, &st) != nil {
		return "?"
	}
	return st.Status
}

// WaitStatus waits for one of QEMU's run states; returns the last state seen.
func (m *Machine) WaitStatus(timeout time.Duration, want ...string) string {
	st := "?"
	wait.Until(timeout, time.Second, func() bool {
		st = m.Status()
		return slices.Contains(want, st)
	})
	return st
}

// Diagnose returns QEMU's run state and takes a screenshot of the guest (for a VM that
// doesn't answer).
func (m *Machine) Diagnose(tag string) string {
	shot := filepath.Join(m.Work, fmt.Sprintf("screen_%s_%s.png", tag, time.Now().Format("150405")))
	q, err := qmp.Dial(m.qmpSock())
	if err != nil {
		return fmt.Sprintf("QEMU unreachable (%v); see %s", err, qemuLog())
	}
	defer q.Close()
	st, _ := q.Cmd("query-status", nil)
	_, _ = q.Cmd("screendump", qmp.Args{"filename": shot, "format": "png"})
	return fmt.Sprintf("QEMU status %s, screenshot %s%s", string(st), shot, crashes())
}

// crashes returns what QEMU logged of the guest's bugchecks since it was started: Windows tells the
// hypervisor the code and its parameters, also when it can't write a dump.
func crashes() string {
	log, err := os.ReadFile(qemuLog())
	if err != nil {
		return ""
	}
	var found string
	for _, line := range strings.Split(string(log), "\n") {
		if _, crash, ok := strings.Cut(line, "HV crash parameters: "); ok {
			found += "; bugcheck " + crash
		}
	}
	return found
}

// waitExit waits for a process of the host to end.
func waitExit(pid int, timeout time.Duration) {
	wait.Until(timeout, 500*time.Millisecond, func() bool { return syscall.Kill(pid, 0) != nil })
}

// Hung reports whether QEMU runs but doesn't answer on QMP (its main loop is blocked: the
// guest is unreachable too).
func (m *Machine) Hung() bool {
	return m.Running() && m.Status() == "?"
}

// Recover kills QEMU (hung, or with a guest that doesn't answer) and boots a fresh one. The
// test disks are dropped: the test that hung is over.
func (m *Machine) Recover(timeout time.Duration) error {
	shot := m.Diagnose("recover")
	if m.Hung() {
		shot += "; " + m.hangReport()
	}
	if pid := m.pid(); pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL) // a blocked main loop ignores SIGTERM
		waitExit(pid, 30*time.Second)
	}
	_ = m.make("stop") // swtpm and pid files
	m.disks = map[string]*Disk{}
	m.BootRecoveries = append(m.BootRecoveries, "QEMU killed and restarted ("+shot+")")
	if err := m.make("start"); err != nil {
		return err
	}
	if !m.WaitBoot(timeout) {
		return fmt.Errorf("VM didn't come back after QEMU was restarted: %s", m.Diagnose("recover2"))
	}
	return nil
}

// quitQEMU stops and quits QEMU (no guest shutdown), then the TPM emulator.
func (m *Machine) quitQEMU() {
	pid := m.pid()
	if q, err := qmp.Dial(m.qmpSock()); err == nil {
		_, _ = q.Cmd("stop", nil)
		_, _ = q.Cmd("quit", nil) // QEMU may close the socket before replying
		q.Close()
	}
	if pid > 0 {
		waitExit(pid, time.Minute)
	}
	_ = m.make("stop") // swtpm and pid files
}

// restart quits QEMU and starts a fresh one (paused: the caller continues it). It returns the test
// disks that were plugged in, for replug.
func (m *Machine) restart(paused bool, whileOff func()) (map[string]*Disk, error) {
	disks := m.disks
	m.cuts++
	m.quitQEMU()
	m.disks = map[string]*Disk{}
	if whileOff != nil {
		whileOff()
	}
	var env []string
	if paused {
		env = append(env, "WL_START_PAUSED=1")
	}
	return disks, m.make("start", env...)
}

// replug attaches disks again (those keep accepts; nil: all) and returns the ones left out.
func (m *Machine) replug(disks map[string]*Disk, keep func(id string) bool) (map[string]*Disk, error) {
	left := map[string]*Disk{}
	for _, id := range slices.Sorted(maps.Keys(disks)) {
		d := disks[id]
		if keep != nil && !keep(id) {
			left[id] = d
			continue
		}
		if err := m.Attach(id, d.Image, d.Opts); err != nil {
			return nil, err
		}
	}
	return left, nil
}

// WaitBoot waits for Windows after a reset. Now and then Windows Boot Manager stops at its
// recovery screen after an unclean reset ("Your PC couldn't turn off properly", 0xc000000f),
// before Windows or any driver of ours runs; it waits for a key and eventually powers off.
// Do what a user would: press Enter, or press reset if the guest powered off. (Nothing of the
// guest's has touched the test disks by then.)
func (m *Machine) WaitBoot(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	start := time.Now()
	lastKey := start
	time.Sleep(15 * time.Second)
	for time.Now().Before(deadline) {
		if m.Guest.Wait(30 * time.Second) {
			return true
		}
		switch st := m.Status(); {
		case st == "shutdown":
			m.BootRecoveries = append(m.BootRecoveries, "reset after a guest power-off at the boot manager")
			if q, err := qmp.Dial(m.qmpSock()); err == nil {
				m.cuts++
				_, _ = q.Cmd("system_reset", nil)
				_, _ = q.Cmd("cont", nil)
				q.Close()
			}
			lastKey = time.Now()
		case time.Since(start) > 2*time.Minute && time.Since(lastKey) > time.Minute:
			m.Diagnose("boot")
			m.BootRecoveries = append(m.BootRecoveries, "Enter at the boot screen")
			_ = m.QMP("send-key", qmp.Args{"keys": []any{map[string]any{"type": "qcode", "data": "ret"}}}, nil)
			lastKey = time.Now()
		}
	}
	return false
}

// Reboot restarts the guest (orderly shutdown).
func (m *Machine) Reboot(timeout time.Duration) error {
	_, _ = m.Guest.PS("shutdown.exe /r /t 0 /f", 30*time.Second)
	time.Sleep(20 * time.Second)
	if m.WaitBoot(min(timeout, 5*time.Minute)) { // (it takes 15 s as a rule)
		return nil
	}
	// After many warm resets in one QEMU process the emulated TPM can leave Windows Boot
	// Manager unable to unlock the BitLocker system disk (0xc000000f or 0xc0000001, before any
	// driver of ours runs). A fresh QEMU and TPM emulator cure it; the test disks are plugged back in.
	shot := m.Diagnose("reboot")
	m.BootRecoveries = append(m.BootRecoveries, "QEMU and swtpm restarted: the boot manager couldn't start Windows after a reboot")
	disks, err := m.restart(false, nil)
	if err != nil {
		return err
	}
	if !m.WaitBoot(timeout) {
		return fmt.Errorf("VM didn't come back after a reboot (%s), nor after restarting QEMU: %s", shot, m.Diagnose("reboot2"))
	}
	_, err = m.replug(disks, nil)
	return err
}

// ColdReboot shuts Windows down and boots it in a fresh QEMU and TPM emulator, plugging the
// test disks back in: what Reboot falls back to, without the warm reset that now and then
// leaves the firmware or the boot manager stuck (seen after many in one QEMU process).
func (m *Machine) ColdReboot(timeout time.Duration) error {
	_, _ = m.Guest.PS("shutdown.exe /s /t 0 /f", 30*time.Second)
	if st := m.WaitStatus(3*time.Minute, "shutdown"); st != "shutdown" {
		m.BootRecoveries = append(m.BootRecoveries, "Windows didn't power off for a cold reboot ("+st+"): QEMU quit")
	}
	disks, err := m.restart(false, nil)
	if err != nil {
		return err
	}
	if !m.WaitBoot(timeout) {
		return fmt.Errorf("VM didn't come back after a cold reboot: %s", m.Diagnose("coldreboot"))
	}
	_, err = m.replug(disks, nil)
	return err
}

// HardReset presses reset: no flush, no shutdown.
func (m *Machine) HardReset(timeout time.Duration) error {
	m.cuts++
	if err := m.QMP("system_reset", nil, nil); err != nil {
		return err
	}
	if !m.WaitBoot(timeout) {
		return fmt.Errorf("VM didn't come back after a reset: %s", m.Diagnose("reset"))
	}
	return nil
}

// hangReport writes what can be seen of a hung QEMU without ptrace (Yama forbids attaching
// a debugger): each thread's state and kernel wait channel, and the counters of the cache
// disks' NBD servers (a main loop stuck draining a request the server never answered shows
// a client and a request count that doesn't move). Returns where it went.
func (m *Machine) hangReport() string {
	var b strings.Builder
	pid := m.pid()
	tasks, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*", pid))
	for _, t := range tasks {
		comm, _ := os.ReadFile(filepath.Join(t, "comm"))
		wchan, _ := os.ReadFile(filepath.Join(t, "wchan"))
		stat, _ := os.ReadFile(filepath.Join(t, "stat"))
		state := ""
		if i := strings.LastIndexByte(string(stat), ')'); i >= 0 && i+2 < len(stat) {
			state = string(stat[i+2 : i+3])
		}
		fmt.Fprintf(&b, "thread %s %-16s %s %s\n", filepath.Base(t), strings.TrimSpace(string(comm)), state, wchan)
	}
	for id, d := range m.disks {
		if d.Opts.Cache != nil {
			st := d.Opts.Cache.Stats()
			fmt.Fprintf(&b, "disk %s: NBD cache %+v\n", id, st)
			time.Sleep(2 * time.Second)
			fmt.Fprintf(&b, "disk %s: 2 s later %+v\n", id, d.Opts.Cache.Stats())
		}
	}
	path := filepath.Join(m.Work, "qemu_hang_"+time.Now().Format("150405")+".txt")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "hang report: " + err.Error()
	}
	return "hang report " + path
}
