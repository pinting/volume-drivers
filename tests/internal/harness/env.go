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

// DefaultMemory is the VM's memory, in MiB, for tests that don't ask for more.
const DefaultMemory = 4096

// Env holds state shared across all test instances in a run.
type Env struct {
	Root string      // repository root
	Work string      // scratch images, logs, results
	VM   *vm.Machine // Windows test VM controller
	Seed uint64      // base deterministic seed

	// OneWindows has all tests run in the same Windows, one after the other, as on a computer that stays on for days,
	// until one fails or changes it. Else each gets a new one, so that nothing depends on what ran before.
	OneWindows bool

	// Profile is the kind of Windows that the tests run on; one that needs the desktop gets it all the same.
	Profile Profile

	Stopped error // why the host can't go on with the tests

	cache   map[string]any // per-run cached values (e.g. differential baselines, built tools)
	current Profile        // what the VM is now
	dirty   string         // why the next test needs a new Windows ("": it doesn't)
	swapped int64          // the host's swap space in use when the run began

	interrupted atomic.Bool
}

// Interrupt ends the VM before the process exits. The test that runs fails by that, which says nothing about it: it gets
// no result.
func (e *Env) Interrupt() error {
	e.interrupted.Store(true)

	return e.VM.Kill()
}

// NewEnv initializes a run's state and its scratch directory (work, ram: "" means the default), and takes the VM.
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

	// The lock comes first: what is removed then may be the disks of a run that is going on.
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

// clearDirectories removes what an earlier run left.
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
