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
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/agent"
	"volume-drivers.test/internal/runtime/qmp"
)

// DefaultRAM is where the VM's layers and state are, unless .env says otherwise.
const DefaultRAM = "/tmp/volume-drivers"

const defaultCPUs = 6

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
	}

	m := &Machine{
		Base:   filepath.Join(root, "vm", "windows11.qcow2"),
		Dir:    filepath.Join(ram, "vm"),
		Dist:   filepath.Join(root, "dist"),
		Work:   work,
		Memory: 4096,
		CPUs:   countCPUs(),
		disks:  map[string]*Disk{},
	}

	m.Guest = &Guest{
		m:       m,
		User:    adminUser,
		pass:    adminPass,
		ToolDir: GuestToolDir,
	}

	return m
}

// countCPUs reads WLTEST_CPUS, for computers with fewer CPUs than the VM usually has.
func countCPUs() int {
	count, err := strconv.Atoi(os.Getenv("WLTEST_CPUS"))

	if err != nil || count < 1 {
		return defaultCPUs
	}

	return count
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

// GetUptime returns how long Windows has been running.
func (m *Machine) GetUptime() (time.Duration, error) {
	status, err := m.agent().Status()

	return status.Uptime, err
}

// Responds checks that Windows runs, its agent answers within limit and no process is stuck; else it says what is
// wrong.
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

// DescribeAgent describes what the guest's agent says of itself.
func (m *Machine) DescribeAgent() string {
	st, err := m.agent().Status()

	if err != nil {
		return err.Error()
	}

	return fmt.Sprintf("%+v", st)
}

// Connect takes over the VM that runs already, for tools (another process owns it).
func (m *Machine) Connect() error {
	if _, ok := findQEMU(m.Dir); !ok {
		return errOff
	}

	q, err := dialQEMU(m.Dir, "qmp-cli.sock")

	if err != nil {
		return err
	}

	m.q = q

	return nil
}

// LogSetup says how the VM is set up.
func (m *Machine) LogSetup() {
	var names []string

	for _, l := range m.layers {
		names = append(names, fmt.Sprintf("%s (%d MiB)", l.Name, getAllocated(m.layerFile(m.layers[:len(names)+1]))>>20))
	}

	report.Logf("VM: %d MiB of memory, %d CPUs; layers: %s", m.Memory, m.CPUs, strings.Join(append(names, "top"), ", "))
}
