// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/agent"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/runtime/qmp"
)

// PowerCut cuts the power of the whole machine. Disks with a volatile cache lose some or all of the
// writes that haven't been flushed. QEMU is ended, Windows boots in a new one, and the test disks
// are attached again. It returns the statistics for each disk.
//
// The power of the test disks is cut while the guest is still running. After this they fail all
// requests, so nothing written later can be acknowledged. C: isn't being tested, so it keeps
// everything that Windows has written.
func (m *Machine) PowerCut(caches []*nbdcache.Server, seed uint64, p float64) ([]nbdcache.CrashResult, error) {
	var res []nbdcache.CrashResult

	for i, c := range caches {
		res = append(res, c.Crash(seed+uint64(i), p))
	}

	disks, err := m.restart(func(string) bool { return false }, func() {
		for _, c := range caches {
			c.PowerOn()
		}
	})

	if err != nil {
		return res, fmt.Errorf("after the power cut: %w", err)
	}

	// do this last, as otherwise Windows would check the filesystems while booting, before the test
	// gets to see them
	return res, m.plug(disks)
}

const suspendPS = "Add-Type -Namespace WL -Name Power -MemberDefinition " +
	"'[DllImport(\"powrprof.dll\")] public static extern bool SetSuspendState(bool hibernate, bool force, bool noWakeEvents);'\n" +
	"Start-Sleep 2\n[WL.Power]::SetSuspendState($false, $false, $false)\n"

// Suspend puts the guest to sleep (S3), like Start > Power > Sleep, and wakes it after a while.
func (m *Machine) Suspend(asleep time.Duration) error {
	if _, err := m.Guest.Spawn("powershell -NoProfile -NonInteractive -EncodedCommand " + agent.EncodedCommand(suspendPS)); err != nil {
		return err
	}

	if st := m.q.waitStatus(downLimit, "suspended"); st != "suspended" {
		return fmt.Errorf("the guest didn't go to sleep (QEMU status %s): %s", st, m.Diagnose("sleep"))
	}

	report.Logf("guest asleep (S3) for %s", asleep)
	time.Sleep(asleep)

	if err := m.QMP("system_wakeup", nil, nil); err != nil {
		return err
	}

	if err := m.waitReady(bootLimit); err != nil {
		return fmt.Errorf("the guest didn't wake up: %w: %s", err, m.Diagnose("wake"))
	}

	return nil
}

// ScanRAM passes the guest's physical memory to scan, as an ELF core using a FIFO at path. The
// guest is paused during this. scan has to read all of it. This way we don't need a file for the 8
// GiB of memory, as the work directory is in the host's RAM.
func (m *Machine) ScanRAM(path string, scan func(io.Reader) error) error {
	pipe, err := filepath.Abs(path)

	if err != nil {
		return err
	}

	_ = os.Remove(pipe)

	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		return err
	}

	defer os.Remove(pipe)

	scanned := make(chan error, 1)

	go func() { scanned <- scanPipe(pipe, scan) }()

	if err := m.QMP("dump-guest-memory", qmp.Args{"paging": false, "protocol": "file:" + pipe}, nil); err != nil {
		if errors.Is(err, qmp.ErrHung) { // this has actually happened, with QEMU opening the pipe but not writing anything
			err = fmt.Errorf("%w\n%s", err, m.q.describeThreads(readPID(m.q.dir)))
			_ = m.q.kill() // otherwise it would keep the pipe open, and the reader would wait forever
		}

		releaseReader(pipe)

		<-scanned

		return err
	}

	return <-scanned
}

func scanPipe(pipe string, scan func(io.Reader) error) error {
	file, err := os.Open(pipe) // waits until QEMU has opened it

	if err != nil {
		return err
	}

	defer file.Close()

	err = scan(file)
	_, _ = io.Copy(io.Discard, file) // QEMU mustn't get blocked by a full pipe

	return err
}

// releaseReader ends a read of the pipe if QEMU has never opened it.
func releaseReader(pipe string) {
	if file, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
		file.Close()
	}
}

// Hibernation describes a hibernation (S4) and what to do during it.
type Hibernation struct {
	Command    string               // command to run in the guest, defaults to "shutdown.exe /h"
	AtPowerOff func() error         // called while QEMU is paused at the power-off and still has the guest's memory
	WhileOff   func()               // called after QEMU has exited, when the images can be read on the host
	Keep       func(id string) bool // which disks to attach again before the firmware runs, or nil for all
}

// Hibernate makes Windows save its memory to hiberfil.sys and power off. QEMU pauses at that point,
// and AtPowerOff is called. After QEMU has been ended, WhileOff is called. Then a new QEMU is
// started with the disks to be kept, and Windows resumes. It returns the disks that were left out.
// An error from AtPowerOff is only returned after resuming, so that the test can clean up.
func (m *Machine) Hibernate(h Hibernation) (map[string]*Disk, error) {
	if h.Command == "" {
		h.Command = "shutdown.exe /h"
	}

	if _, err := m.Guest.Spawn(h.Command); err != nil {
		return nil, err
	}

	if err := m.waitDown(downLimit, "hibernation"); err != nil {
		return nil, err
	}

	report.Logf("guest hibernated (S4) and powered off (%s)", h.Command)

	var failure error

	if h.AtPowerOff != nil {
		failure = h.AtPowerOff()
	}

	left, err := m.restart(h.Keep, h.WhileOff)

	if err != nil {
		return nil, fmt.Errorf("resuming from hibernation: %w", err)
	}

	return left, failure
}
