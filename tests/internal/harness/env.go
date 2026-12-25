// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"os"
	"path/filepath"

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
}

// NewEnv initializes a run's state and its scratch directory (work, ram: "" means the default), and takes the VM.
func NewEnv(root, work, ram string, seed uint64) (*Env, error) {
	if work == "" {
		work = DefaultWorkDir
	}
	// scratch left by an earlier run (per-test directories, shared caches)
	for _, d := range []string{"t", "shared"} {
		_ = os.RemoveAll(filepath.Join(work, d))
	}
	if err := os.MkdirAll(filepath.Join(work, "shared"), 0o755); err != nil {
		return nil, err
	}
	e := &Env{Root: root, Work: work, VM: vm.New(root, ram, work), Seed: seed, cache: map[string]any{}}
	if err := e.VM.Lock(); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(e.SharedRAMPath(""))
	if err := os.MkdirAll(e.SharedRAMPath(""), 0o755); err != nil {
		return nil, err
	}
	for _, dir := range []string{work, filepath.Dir(e.VM.Dir)} {
		if err := checkPlace(dir); err != nil {
			return nil, err
		}
	}
	_, e.swapped = memory()
	return e, e.checkHost()
}
