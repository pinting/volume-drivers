// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/wait"
)

func pidFile(dir string) string {
	return filepath.Join(dir, "qemu.pid")
}

func readPID(dir string) int {
	data, _ := os.ReadFile(pidFile(dir))
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))

	return pid
}

// findQEMU returns the PID of the QEMU that uses dir, and whether it's still running.
func findQEMU(dir string) (int, bool) {
	pid := readPID(dir)

	return pid, isQEMU(dir, pid)
}

// isQEMU returns whether a process is the QEMU that uses dir, and still running.
func isQEMU(dir string, pid int) bool {
	if pid <= 0 {
		return false
	}

	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))

	if err != nil {
		return false
	}

	if len(cmdline) == 0 { // it's exiting, and its memory has been freed along with the command line
		return isEnding(pid)
	}

	return strings.Contains(string(cmdline), pidFile(dir))
}

// isEnding returns whether a process without any memory might still have ports and files open. This
// is the case until its last thread has ended. If the first thread ends before the others it's
// already a zombie.
func isEnding(pid int) bool {
	threads, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/stat", pid))

	return slices.ContainsFunc(threads, func(file string) bool {
		stat, err := os.ReadFile(file)
		_, state, _ := strings.Cut(string(stat), ") ")

		return err == nil && !strings.HasPrefix(state, "Z") && !strings.HasPrefix(state, "X")
	})
}

func killQEMU(dir string) error {
	return killProcess(dir, readPID(dir))
}

// killProcess kills a process if it's the QEMU that uses dir.
func killProcess(dir string, pid int) error {
	if !isQEMU(dir, pid) {
		return nil
	}

	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}

	if !waitQEMUGone(dir, pid, 30*time.Second) {
		return fmt.Errorf("QEMU (process %d) doesn't end", pid)
	}

	_ = os.Remove(pidFile(dir))

	return nil
}

// waitQEMUGone waits for the process itself. When QEMU quits it deletes its PID file long before it
// closes its ports.
func waitQEMUGone(dir string, pid int, limit time.Duration) bool {
	return wait.Until(limit, 20*time.Millisecond, func() bool {
		return !isQEMU(dir, pid)
	})
}
