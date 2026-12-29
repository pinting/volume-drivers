// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/runtime/qmp"
)

// TakeCrashes returns the bugchecks since the last call. Windows tells the hypervisor about each of
// these, even if it can't write a dump.
func (m *Machine) TakeCrashes() []string {
	m.noteCrash()

	crashes := m.crashes
	m.crashes = nil

	if m.q != nil {
		m.q.changeState(func(s *state) { s.crash, s.parameters = "", nil })
	}

	return crashes
}

// noteCrash records the crash of a QEMU that's about to be ended.
func (m *Machine) noteCrash() {
	if m.q == nil {
		return
	}

	if crash := m.q.describeCrash(); crash != "" && !slices.Contains(m.crashes, crash) {
		m.crashes = append(m.crashes, crash)
	}
}

// AnalyzeCrash boots Windows again after a crash, and returns the debugger's analysis of the dump.
func (m *Machine) AnalyzeCrash() (string, error) {
	if status := m.q.waitStatus(downLimit, "shutdown"); status != "shutdown" {
		return "", fmt.Errorf("Windows is still writing its dump (QEMU: %s): %s", status, m.Diagnose("dump"))
	}

	if _, err := m.restart(func(string) bool { return false }, nil); err != nil {
		return "", err
	}

	// for some bugchecks the first parameter is the thread concerned, which might not be the current
	// one
	return m.Guest.AnalyzeDump("!thread @$bug_param1 1f", "dt nt!_ETHREAD @$bug_param1 Cid StartAddress Win32StartAddress ExitStatus IrpList")
}

// CrashDump crashes Windows using an NMI and returns an analysis of the dump. This is for hangs,
// and for leaks where the only symptom is that something never gets released, as the dump shows who
// is holding it. commands are additional ones for the debugger.
func (m *Machine) CrashDump(commands ...string) (string, error) {
	if err := m.QMP("inject-nmi", nil, nil); err != nil {
		return "", err
	}

	if status := m.q.waitStatus(downLimit, "shutdown"); status != "shutdown" {
		return "", fmt.Errorf("the NMI didn't crash Windows (QEMU: %s)", status)
	}

	if _, err := m.restart(func(string) bool { return false }, nil); err != nil {
		return "", err
	}

	m.crashes = nil // we caused this one ourselves

	return m.Guest.AnalyzeDump(commands...)
}

// Diagnose describes a VM that isn't doing what it should, including a screenshot.
func (m *Machine) Diagnose(tag string) string {
	if m.q == nil {
		return "no QEMU runs"
	}

	status := m.q.status()

	if status == "?" {
		return "QEMU hangs or has ended; its threads:\n" + m.q.describeThreads(readPID(m.q.dir)) + m.describeCaches()
	}

	state := m.q.readState()
	parts := []string{"QEMU's state: " + status, state.crash, state.ended, state.fault}
	screenshot := filepath.Join(m.Work, fmt.Sprintf("screen_%s_%s.png", tag, time.Now().Format("150405")))

	if m.QMP("screendump", qmp.Args{"filename": screenshot, "format": "png"}, nil) == nil {
		parts = append(parts, "screenshot: "+screenshot)
	}

	parts = append(parts, m.readAgentMessages())
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })

	return strings.Join(parts, "; ")
}

// readAgentMessages returns the last messages that the agent has written to the serial port.
func (m *Machine) readAgentMessages() string {
	data, err := os.ReadFile(filepath.Join(m.Dir, "serial.log"))

	if err != nil {
		return ""
	}

	lines := strings.FieldsFunc(string(data), func(r rune) bool { return r == '\r' || r == '\n' })
	lines = slices.DeleteFunc(lines, func(line string) bool { return !strings.HasPrefix(line, "WLAGENT") })

	return "the agent's last messages: " + strings.Join(lines[max(len(lines)-3, 0):], ", ")
}

// describeCaches returns the counters of the disks that we serve ourselves, twice. If one of these
// doesn't reply to a request, QEMU's main loop hangs.
func (m *Machine) describeCaches() string {
	first := m.readCaches()

	if first == "" {
		return ""
	}

	time.Sleep(2 * time.Second)

	return first + m.readCaches()
}

func (m *Machine) readCaches() string {
	var out strings.Builder

	for id, disk := range m.disks {
		if disk.Opts.Cache != nil {
			fmt.Fprintf(&out, "disk %s: NBD cache %+v\n", id, disk.Opts.Cache.Stats())
		}
	}

	return out.String()
}
