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

// findQEMU returns the process of the QEMU of dir and whether it still runs.
func findQEMU(dir string) (int, bool) {
	pid := readPID(dir)

	if pid <= 0 {
		return 0, false
	}

	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))

	if err != nil {
		return pid, false
	}

	if len(cmdline) == 0 { // it is ending: its memory is gone, and the command line with it
		return pid, isEnding(pid)
	}

	return pid, strings.Contains(string(cmdline), pidFile(dir))
}

// isEnding reports whether a process without memory may still have its ports and files: until its last thread has ended.
// The first one is a zombie before that, if it ended earlier than the others.
func isEnding(pid int) bool {
	threads, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/stat", pid))

	return slices.ContainsFunc(threads, func(file string) bool {
		stat, err := os.ReadFile(file)
		_, state, _ := strings.Cut(string(stat), ") ")

		return err == nil && !strings.HasPrefix(state, "Z") && !strings.HasPrefix(state, "X")
	})
}

func killQEMU(dir string) error {
	pid, ok := findQEMU(dir)

	if !ok {
		return nil
	}

	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}

	if !waitQEMUGone(dir, 30*time.Second) {
		return fmt.Errorf("QEMU (process %d) doesn't end", pid)
	}

	_ = os.Remove(pidFile(dir))

	return nil
}

func waitQEMUGone(dir string, limit time.Duration) bool {
	return wait.Until(limit, 20*time.Millisecond, func() bool {
		_, running := findQEMU(dir)

		return !running
	})
}
