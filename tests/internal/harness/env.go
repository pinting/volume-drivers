// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"

	"volume-drivers.test/internal/runtime/vm"
)

// DefaultWorkDir is the default directory for test disks, logs and results.
const DefaultWorkDir = "/tmp/volume-drivers"

// DefaultMemory is the VM's memory in MiB, unless a test asks for more.
const DefaultMemory = 4096

// Env contains the state shared by all tests of a run.
type Env struct {
	Root string      // root of the repository
	Work string      // directory for images, logs and results
	VM   *vm.Machine // the Windows test VM
	Seed uint64      // seed for the whole run

	// OneWindows means that all tests run in the same Windows, one after another, as on a computer
	// that stays on for days. It's only replaced if a test fails or makes changes to it. Otherwise
	// each test gets a new one, so that nothing depends on the previous tests.
	OneWindows bool

	// Profile is the type of Windows that the tests run on. Tests that need the desktop get it in any
	// case.
	Profile Profile

	Stopped error // the reason why the host can't carry on with the tests

	cache   map[string]any // values that are only computed once per run, such as baselines and tools
	current Profile        // current state of the VM
	dirty   string         // the reason why the next test needs a new Windows, or "" if it doesn't
	swapped int64          // the host's swap usage at the start of the run

	interrupted atomic.Bool
}

// Interrupt stops the VM before the process exits. The current test fails because of this, so it
// doesn't get a result.
func (e *Env) Interrupt() error {
	e.interrupted.Store(true)

	return e.VM.Kill()
}

// NewEnv sets up the state and the directories for a run, and takes ownership of the VM. If work or
// ram are empty the defaults are used.
func NewEnv(root, work, ram string, seed uint64) (*Env, error) {
	if work == "" {
		work = DefaultWorkDir
	}

	e := &Env{
		Root:  root,
		Work:  work,
		VM:    vm.New(root, ram, work),
		Seed:  seed,
		cache: map[string]any{},
	}

	// Take the lock first, as otherwise we could be deleting the disks of a run that's still in
	// progress.
	if err := e.VM.Lock(); err != nil {
		return nil, err
	}

	if err := e.clearDirectories(); err != nil {
		return nil, err
	}

	for _, dir := range []string{work, filepath.Dir(e.VM.Dir)} {
		if err := checkPlace(dir); err != nil {
			return nil, err
		}
	}

	_, e.swapped = readMemory()

	if err := e.checkHost(); err != nil {
		return nil, err
	}

	return e, nil
}

// clearDirectories deletes the files of the previous run.
func (e *Env) clearDirectories() error {
	shared := []string{e.SharedPath(""), e.SharedRAMPath("")}

	for _, dir := range append(shared, filepath.Join(e.Work, "t")) {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("failed to remove what an earlier run left: %w", err)
		}
	}

	for _, dir := range shared {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	return nil
}
