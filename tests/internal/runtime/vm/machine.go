// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package vm drives the Windows 11 test VM: its system disk's layers, QEMU, hot-plugged test disks, power
// events (reboots, power cuts, sleep, hibernation), and the guest through its agent.
package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/agent"
	"volume-drivers.test/internal/runtime/qmp"
)

// DefaultRAM is where the VM's layers and state are: in the host's memory.
const DefaultRAM = "/ram/volume-drivers"

// Machine is the VM: QEMU, its test disks and the guest.
type Machine struct {
	Base   string // the image of the system disk that is never written to
	Dir    string // the running VM's files
	Dist   string // the drivers as they're installed, for their symbols
	Work   string // where screenshots and the like go
	Memory int    // MiB
	CPUs   int
	Guest  *Guest // the administrator's session

	q      *qemu            // nil: no QEMU
	layers []Layer          // the system disk above Base, but for its top
	disks  map[string]*Disk // attached test disks, plugged in again after a reboot

	crashes []string    // bugchecks since Crashes was called
	stuck   atomic.Bool // a process can't be ended: Windows hangs, although its agent answers
	Events  []string    // what had to be done to get Windows to boot; the harness reports and empties it
}

// New describes the VM of the repository at root; ram is the directory for its layers ("": DefaultRAM).
func New(root, ram, work string) *Machine {
	if ram == "" {
		ram = DefaultRAM

		if _, err := os.Stat(filepath.Dir(ram)); err != nil {
			ram = filepath.Join(os.TempDir(), "volume-drivers")
		}
	}

	m := &Machine{Base: filepath.Join(root, "vm", "windows11.qcow2"), Dir: filepath.Join(ram, "vm"), Work: work,
		Dist:   filepath.Join(root, "dist"),
		Memory: 4096, CPUs: 6, disks: map[string]*Disk{}}

	m.Guest = &Guest{m: m, User: adminUser, pass: adminPass, ToolDir: GuestToolDir}

	return m
}

// Lock keeps every other harness away from the VM until this process ends.
func (m *Machine) Lock() error {
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return err
	}

	f, err := os.OpenFile(filepath.Join(filepath.Dir(m.Dir), "lock"), os.O_CREATE|os.O_RDWR, 0o644)

	if err != nil {
		return err
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		who, _ := io.ReadAll(f)

		f.Close()

		return fmt.Errorf("the VM is in use by process %s", who)
	}

	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(fmt.Sprint(os.Getpid())), 0)
	lock = f

	return nil
}

var lock *os.File // (open as long as the process runs)

var errOff = errors.New("the VM is off")

// off is the context of a guest that isn't there.
var off = func() context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())

	cancel(errOff)

	return ctx
}()

func (m *Machine) agent() *agent.Client {
	if m.q == nil {
		return agent.NewClient(off, AgentAddress)
	}

	return agent.NewClient(m.q.up, AgentAddress)
}

// QMP runs one QMP command and decodes its result into out (may be nil).
func (m *Machine) QMP(name string, args qmp.Args, out any) error {
	if m.q == nil {
		return errOff
	}

	return m.q.mon.Call(name, args, out)
}

// Up says whether Windows runs, as far as QEMU knows; if not, why.
func (m *Machine) Up() error {
	if m.q == nil {
		return errOff
	}

	return context.Cause(m.q.up)
}

// Status is QEMU's run state ("running", "shutdown", "suspended", ...; "?" if it doesn't answer).
func (m *Machine) Status() string {
	if m.q == nil {
		return "off"
	}

	return m.q.status()
}

// Responds checks that Windows runs, its agent answers within limit and no process is stuck; else it says what is wrong.
func (m *Machine) Responds(limit time.Duration) error {
	if m.stuck.Load() && m.Up() == nil {
		return agent.ErrStuck
	}

	var err error

	wait.Until(limit, time.Second, func() bool {
		if m.Up() != nil {
			return true
		}

		_, err = m.agent().Status()

		return err == nil
	})

	if up := m.Up(); up != nil {
		return up
	}

	return err
}

// AgentStatus describes what the guest's agent says of itself.
func (m *Machine) AgentStatus() string {
	st, err := m.agent().Status()

	if err != nil {
		return err.Error()
	}

	return fmt.Sprintf("%+v", st)
}

const (
	// bootLimit is how long Windows may take to start (it needs about 12 s).
	bootLimit = 3 * time.Minute
	// downLimit is how long it may take to shut down (or to hibernate, or to write a crash dump).
	downLimit = 4 * time.Minute
)

// boot starts QEMU with the test disks plugged in before the firmware runs, as disks that stayed connected are,
// and waits for Windows. A boot that doesn't get anywhere is tried once more, and reported.
func (m *Machine) boot(disks map[string]*Disk) error {
	m.stuck.Store(false)

	var problem error

	for try := 1; try <= 2; try++ {
		var err error

		if m.q, err = startQEMU(m.Dir, hardware{disk: m.top(), memory: m.Memory, cpus: m.CPUs, paused: true}); err != nil {
			return err
		}

		m.disks = map[string]*Disk{}

		if err := m.plug(disks); err != nil {
			return err
		}

		if err := m.QMP("cont", nil, nil); err != nil {
			return err
		}

		if problem = m.waitReady(bootLimit); problem == nil {
			return nil
		}

		if crash, _, fault := m.q.state(); crash != "" || fault != "" {
			return fmt.Errorf("Windows didn't start: %w", problem)
		}

		what := fmt.Sprintf("a boot stopped (%v): %s", problem, m.Diagnose("boot"))
		m.Events = append(m.Events, what)

		if err := m.q.quit(); err != nil {
			return err
		}
	}

	return fmt.Errorf("Windows didn't start, twice: %w", problem)
}

// waitReady waits until Windows has started and the agent says that the tests may begin.
func (m *Machine) waitReady(limit time.Duration) error {
	waiting := "the agent"

	if wait.Until(limit, 200*time.Millisecond, func() bool {
		st, err := m.agent().Status()

		if err == nil {
			waiting = st.Waiting
		}

		return err == nil && st.Ready || m.Up() != nil
	}) {
		return m.Up()
	}

	return fmt.Errorf("not ready after %s: still waiting for %s", limit, waiting)
}

// waitDown waits until the guest is off; as is what caused it.
func (m *Machine) waitDown(limit time.Duration, as string) error {
	if st := m.q.waitStatus(limit, "shutdown"); st != "shutdown" {
		return fmt.Errorf("Windows didn't go down for %s within %s (QEMU: %s): %s", as, limit, st, m.Diagnose("down"))
	}

	if crash, _, _ := m.q.state(); crash != "" {
		return fmt.Errorf("Windows crashed instead of going down for %s: %s", as, crash)
	}

	return nil
}

// restart ends QEMU, runs whileOff, and boots Windows again with those of the test disks that keep accepts (nil: all).
// It returns the others.
func (m *Machine) restart(keep func(id string) bool, whileOff func()) (map[string]*Disk, error) {
	m.note()

	stay, left := map[string]*Disk{}, map[string]*Disk{}

	for id, d := range m.disks {
		if keep == nil || keep(id) {
			stay[id] = d
		} else {
			left[id] = d
		}
	}

	if err := m.q.quit(); err != nil {
		return nil, err
	}

	if whileOff != nil {
		whileOff()
	}

	return left, m.boot(stay)
}

// goDown has Windows shut down (how: /s) or restart (/r), up to the point where QEMU stops.
func (m *Machine) goDown(how string) error {
	if _, err := m.Guest.Spawn("shutdown.exe " + how + " /t 0 /f"); err != nil {
		return err
	}

	return m.waitDown(downLimit, "a restart or shutdown")
}

// Reboot restarts Windows in an orderly way.
func (m *Machine) Reboot() error {
	if err := m.goDown("/r"); err != nil {
		return err
	}

	_, err := m.restart(nil, nil)

	return err
}

// ShutDown shuts Windows down in an orderly way, and ends QEMU.
func (m *Machine) ShutDown() error {
	if err := m.goDown("/s"); err != nil {
		return err
	}

	err := m.q.quit()
	m.q = nil

	return err
}

// Stop ends the VM at once, and throws away what Windows has written.
func (m *Machine) Stop() error {
	return m.discard()
}

// Kill is Stop for a process that is about to end: other goroutines may still use the VM.
func (m *Machine) Kill() error {
	return errors.Join(killQEMU(m.Dir), os.RemoveAll(m.Dir))
}

// note keeps the crash of a QEMU that is about to go.
func (m *Machine) note() {
	if m.q == nil {
		return
	}

	if crash, _, _ := m.q.state(); crash != "" && !slices.Contains(m.crashes, crash) {
		m.crashes = append(m.crashes, crash)
	}
}

// Crashes returns the bugchecks since the last call: Windows tells the hypervisor of each, also when it can't write
// a dump.
func (m *Machine) Crashes() []string {
	m.note()

	out := m.crashes
	m.crashes = nil

	if m.q != nil {
		m.q.mu.Lock()

		m.q.crash = ""

		m.q.mu.Unlock()
	}

	return out
}

// Autopsy boots a Windows that has crashed once more, and returns the debugger's analysis of the dump it wrote.
func (m *Machine) Autopsy() (string, error) {
	if st := m.q.waitStatus(downLimit, "shutdown"); st != "shutdown" {
		return "", fmt.Errorf("Windows is still writing its dump (QEMU: %s): %s", st, m.Diagnose("dump"))
	}

	if _, err := m.restart(func(string) bool { return false }, nil); err != nil {
		return "", err
	}

	return m.Guest.AnalyzeDump()
}

// CrashDump crashes Windows with an NMI and returns the analysis of its dump, for a hang or a leak that shows only
// as something that never lets go: the dump holds who holds what. commands are the debugger's, on top of its analysis.
func (m *Machine) CrashDump(commands ...string) (string, error) {
	if err := m.QMP("inject-nmi", nil, nil); err != nil {
		return "", err
	}

	if st := m.q.waitStatus(downLimit, "shutdown"); st != "shutdown" {
		return "", fmt.Errorf("the NMI didn't crash Windows (QEMU: %s)", st)
	}

	if _, err := m.restart(func(string) bool { return false }, nil); err != nil {
		return "", err
	}

	m.crashes = nil // (we did that)

	return m.Guest.AnalyzeDump(commands...)
}

// Diagnose describes a VM that doesn't do what it should, with a screenshot of the guest.
func (m *Machine) Diagnose(tag string) string {
	if m.q == nil {
		return "no QEMU runs"
	}

	st := m.q.status()

	if st == "?" {
		return "QEMU hangs or has ended; its threads:\n" + m.q.threads() + m.cacheStats()
	}

	crash, ended, fault := m.q.state()
	out := "QEMU's state: " + st

	for _, s := range []string{crash, ended, fault} {
		if s != "" {
			out += "; " + s
		}
	}

	shot := filepath.Join(m.Work, fmt.Sprintf("screen_%s_%s.png", tag, time.Now().Format("150405")))

	if m.QMP("screendump", qmp.Args{"filename": shot, "format": "png"}, nil) == nil {
		out += "; screenshot: " + shot
	}

	if b, err := os.ReadFile(filepath.Join(m.Dir, "serial.log")); err == nil {
		lines := strings.FieldsFunc(string(b), func(r rune) bool { return r == '\r' || r == '\n' })
		lines = slices.DeleteFunc(lines, func(l string) bool { return !strings.HasPrefix(l, "WLAGENT") })
		out += "; the agent's last messages: " + strings.Join(lines[max(len(lines)-3, 0):], ", ")
	}

	return out
}

// cacheStats shows the counters of the disks that we serve ourselves, twice: QEMU's main loop hangs if one of them
// never answers a request.
func (m *Machine) cacheStats() (out string) {
	for i := range 2 {
		for id, d := range m.disks {
			if d.Opts.Cache != nil {
				out += fmt.Sprintf("disk %s: NBD cache %+v\n", id, d.Opts.Cache.Stats())
			}
		}

		if out != "" && i == 0 {
			time.Sleep(2 * time.Second)
		}
	}

	return out
}

// Connect takes over the VM that runs already, for tools (another process owns it).
func (m *Machine) Connect() (err error) {
	if _, ok := alive(m.Dir); !ok {
		return errOff
	}

	q := &qemu{dir: m.Dir}
	q.up, q.down = context.WithCancelCause(context.Background())

	if q.mon, err = qmp.Dial(filepath.Join(m.Dir, "qmp-cli.sock"), q.event); err != nil {
		return err
	}

	m.q = q

	return nil
}

// Log says how the VM is set up.
func (m *Machine) Log() {
	var names []string

	for _, l := range m.layers {
		names = append(names, fmt.Sprintf("%s (%d MiB)", l.Name, allocated(m.file(m.layers[:len(names)+1]))>>20))
	}

	report.Logf("VM: %d MiB of memory, %d CPUs; layers: %s", m.Memory, m.CPUs, strings.Join(append(names, "top"), ", "))
}
