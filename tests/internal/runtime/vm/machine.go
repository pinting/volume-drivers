// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package vm controls the Windows 11 test VM. This includes the layers of its system disk, QEMU,
// hot-plugging test disks, power events (reboots, power cuts, sleep, hibernation), and using the
// guest through its agent.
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

// DefaultRAM is the default directory for the VM's layers and state, which can be changed in .env.
const DefaultRAM = "/tmp/volume-drivers"

const defaultCPUs = 6

// Machine is the VM, i.e. QEMU, its test disks and the guest.
type Machine struct {
	Base   string // base image of the system disk, which never gets written to
	Dir    string // directory for the files of the running VM
	Dist   string // the drivers as installed, used for symbols
	Work   string // directory for screenshots etc.
	Memory int    // in MiB
	CPUs   int
	Guest  *Guest // session for the administrator

	q      *qemu            // nil if it's not running
	layers []Layer          // layers of the system disk between Base and the top
	disks  map[string]*Disk // test disks that are attached, which get attached again after a reboot

	crashes []string    // bugchecks since the last call of TakeCrashes
	stuck   atomic.Bool // there's a process that can't be killed, so Windows counts as hung although the agent responds
	Events  []string    // anything unusual needed for booting Windows, which the harness reports and then clears
}

// New returns the VM of the repository at root. ram is the directory for its layers, or "" for
// DefaultRAM.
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

// countCPUs returns WLTEST_CPUS if set, for computers with fewer CPUs than the VM normally uses.
func countCPUs() int {
	count, err := strconv.Atoi(os.Getenv("WLTEST_CPUS"))

	if err != nil || count < 1 {
		return defaultCPUs
	}

	return count
}

// Lock prevents all other harnesses from using the VM until this process exits.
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

var lock *os.File // stays open for as long as the process is running

var errOff = errors.New("the VM is off")

// off is the context of a guest that isn't running.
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

// QMP executes a QMP command and decodes its result into out if this isn't nil.
func (m *Machine) QMP(name string, args qmp.Args, out any) error {
	if m.q == nil {
		return errOff
	}

	return m.q.mon.Call(name, args, out)
}

// Up returns an error if Windows isn't running according to QEMU.
func (m *Machine) Up() error {
	if m.q == nil {
		return errOff
	}

	return context.Cause(m.q.up)
}

// Status returns the state according to QEMU, i.e. "running", "shutdown", "suspended" etc., or "?"
// if it doesn't respond.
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

// Responds returns an error unless Windows is running, its agent responds within limit, and there
// are no processes that are stuck.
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

// DescribeAgent returns a description of the agent's status.
func (m *Machine) DescribeAgent() string {
	st, err := m.agent().Status()

	if err != nil {
		return err.Error()
	}

	return fmt.Sprintf("%+v", st)
}

// Connect connects to a VM owned by another process, for tools.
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

// LogSetup logs the configuration of the VM.
func (m *Machine) LogSetup() {
	var names []string

	for _, l := range m.layers {
		names = append(names, fmt.Sprintf("%s (%d MiB)", l.Name, getAllocated(m.layerFile(m.layers[:len(names)+1]))>>20))
	}

	report.Logf("VM: %d MiB of memory, %d CPUs, %s; layers: %s", m.Memory, m.CPUs, getQEMU(), strings.Join(append(names, "top"), ", "))
}
