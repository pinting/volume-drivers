// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"os"
	"time"

	"volume-drivers.test/internal/common/wait"
)

const (
	// bootLimit is the maximum time for starting Windows, which usually takes about 12 s.
	bootLimit = 3 * time.Minute
	// downLimit is the maximum time for shutting down, hibernating or writing a crash dump.
	downLimit = 4 * time.Minute
)

// Reboot restarts Windows normally.
func (m *Machine) Reboot() error {
	if err := m.goDown("/r"); err != nil {
		return err
	}

	_, err := m.restart(nil, nil)

	return err
}

// ShutDown shuts down Windows normally and ends QEMU.
func (m *Machine) ShutDown() error {
	if err := m.goDown("/s"); err != nil {
		return err
	}

	err := m.q.quit()
	m.q = nil

	return err
}

// Stop ends the VM immediately, and discards everything written by Windows.
func (m *Machine) Stop() error {
	return m.discard()
}

// Kill does the same as Stop if the process is about to exit. Other goroutines might still be using
// the VM.
func (m *Machine) Kill() error {
	return errors.Join(killQEMU(m.Dir), os.RemoveAll(m.Dir))
}

// boot starts QEMU and waits for Windows. The test disks are attached before the firmware runs,
// like disks that have stayed connected. If booting gets stuck it's tried once more and reported.
func (m *Machine) boot(disks map[string]*Disk) error {
	m.stuck.Store(false)

	if err := m.start(disks); err != nil {
		return err
	}

	problem := m.waitReady(bootLimit)

	if problem == nil {
		return nil
	}

	if state := m.q.readState(); state.crash != "" || state.fault != "" {
		return fmt.Errorf("Windows didn't start: %w", problem)
	}

	m.Events = append(m.Events, fmt.Sprintf("a boot stopped (%v): %s", problem, m.Diagnose("boot")))

	if err := m.q.quit(); err != nil {
		return err
	}

	if err := m.start(disks); err != nil {
		return err
	}

	if err := m.waitReady(bootLimit); err != nil {
		return fmt.Errorf("Windows didn't start, twice: %w: %s", err, m.Diagnose("boot"))
	}

	return nil
}

func (m *Machine) start(disks map[string]*Disk) error {
	q, err := startQEMU(m.Dir, hardware{disk: m.top(), memory: m.Memory, cpus: m.CPUs, paused: true})

	if err != nil {
		return err
	}

	m.q = q
	m.disks = map[string]*Disk{}

	if err := m.plug(disks); err != nil {
		return err
	}

	return m.QMP("cont", nil, nil)
}

// restart ends QEMU, calls whileOff, and boots Windows again. It attaches the test disks for which
// keep returns true, or all of them if it's nil, and returns the others.
func (m *Machine) restart(keep func(id string) bool, whileOff func()) (map[string]*Disk, error) {
	m.noteCrash()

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

// goDown makes Windows shut down (how: /s) or restart (/r), and waits until QEMU has paused.
func (m *Machine) goDown(how string) error {
	if _, err := m.Guest.Spawn("shutdown.exe " + how + " /t 0 /f"); err != nil {
		return err
	}

	return m.waitDown(downLimit, "a restart or shutdown")
}

// waitReady waits until Windows has started and the agent says that it's ready for the tests.
func (m *Machine) waitReady(limit time.Duration) error {
	waiting := "the agent"
	done := wait.Until(limit, 200*time.Millisecond, func() bool {
		status, err := m.agent().Status()

		if err != nil {
			return m.Up() != nil
		}

		waiting = status.Waiting

		return status.Ready || m.Up() != nil
	})

	if !done {
		return fmt.Errorf("not ready after %s: still waiting for %s", limit, waiting)
	}

	return m.Up()
}

// waitDown waits until the guest is off. as is what caused this.
func (m *Machine) waitDown(limit time.Duration, as string) error {
	if status := m.q.waitStatus(limit, "shutdown"); status != "shutdown" {
		return fmt.Errorf("Windows didn't go down for %s within %s (QEMU: %s): %s", as, limit, status, m.Diagnose("down"))
	}

	if crash := m.q.describeCrash(); crash != "" {
		return fmt.Errorf("Windows crashed instead of going down for %s: %s", as, crash)
	}

	return nil
}
