// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"volume-drivers.test/internal/common/wait"
)

const dyingEnv = "WL_TEST_DYING"

func init() {
	if os.Getenv(dyingEnv) == "" {
		return
	}

	// this is a process whose first thread ends before the others, which happens with QEMU sometimes
	runtime.LockOSThread() // init runs on the first thread
	go func() {
		time.Sleep(time.Second)
		os.Exit(0)
	}()

	time.Sleep(100 * time.Millisecond)

	_, _, _ = syscall.RawSyscall(syscall.SYS_EXIT, 0, 0, 0)
}

// TestAlive checks that QEMU counts as running for as long as it might be using the ports needed by
// the next one.
func TestAlive(t *testing.T) {
	dir := t.TempDir()

	if _, ok := findQEMU(dir); ok {
		t.Error("a QEMU without a pid file is alive")
	}

	cmd := exec.Command(os.Args[0], "-pidfile", pidFile(dir))
	cmd.Env = append(os.Environ(), dyingEnv+"=1")

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	pid := cmd.Process.Pid

	if err := os.WriteFile(pidFile(dir), []byte(strconv.Itoa(pid)), 0o644); err != nil {
		t.Fatal(err)
	}

	empty := func() bool {
		b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))

		return err == nil && len(b) == 0
	}

	if !wait.Until(900*time.Millisecond, time.Millisecond, empty) {
		t.Fatal("the first thread doesn't end")
	}

	if _, ok := findQEMU(dir); !ok {
		t.Error("its other threads run, but it counts as ended")
	}

	if !wait.Until(5*time.Second, time.Millisecond, func() bool { _, ok := findQEMU(dir); return !ok }) {
		t.Error("it has ended, but counts as alive") // it's a zombie, as nobody has waited for it yet
	}

	_ = cmd.Wait()
}

// TestGoneWithoutPIDFile checks that we wait for a QEMU that has deleted its PID file but hasn't
// closed its ports yet.
func TestGoneWithoutPIDFile(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-pidfile", pidFile(dir))
	cmd.Env = append(os.Environ(), dyingEnv+"=1")

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	pid := cmd.Process.Pid // at this point there's no PID file any more

	if waitQEMUGone(dir, pid, 500*time.Millisecond) {
		t.Error("it still runs, but counts as ended")
	}

	if !waitQEMUGone(dir, pid, 5*time.Second) {
		t.Error("it has ended, but counts as alive")
	}

	_ = cmd.Wait()
}
