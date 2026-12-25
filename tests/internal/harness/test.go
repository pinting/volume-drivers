// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package harness runs the integration tests over an orthogonal matrix of
// encryption/block layers (internal/targets/enc: "none", "luks", ...) and file systems
// (internal/targets/fs: "none" for raw block tests, "ntfs", "exfat", "ext4", ...).
//
// Each registered test declares whether it tests a raw block/encryption layer
// (RawBlock: true, no file system) or a file system on top of a block layer
// (RawBlock: false), plus optional constraints (OnlyEnc, OnlyFS, Needs).
package harness

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// Test is a registered integration test.
type Test struct {
	ID    string // short stable ID: L1, F12, E3, B9, P1, S1
	Name  string // short slug: raw-oracle, interop, ext4-automount
	Title string
	Run   func(c *Ctx)

	// RawBlock marks a pure block/encryption-layer test with NO file system (fs = none).
	RawBlock bool

	// OnlyEnc restricts the test to one encryption layer (e.g. "luks" for WinLUKS-specific
	// lifecycle tests, or "none" for raw partition-layout tests). Empty means any layer.
	OnlyEnc    string
	OnlyEncWhy string // optional explanation shown when skipped for other encryption layers

	// OnlyFS restricts the test to one file system (e.g. "ext4"). Empty means any FS.
	OnlyFS string

	// Needs checks file system capabilities required by this test; NeedsWhat names them.
	Needs     func(fs.Caps) bool
	NeedsWhat string

	// SkipOn returns why the test makes no sense with a file system, encrypted or not ("": it does).
	SkipOn func(fileSystem string, encrypted bool) string

	// Reboots marks tests that restart Windows, cut its power or change it: no other test runs in the same one.
	Reboots bool
	// Desktop marks tests about Windows' desktop: Explorer lets go of a disk only with all of the shell there.
	Desktop bool
	// Memory is the memory the VM needs for the test, in MiB (0: DefaultMemory).
	Memory int
	// LowResources marks tests that run only in Driver Verifier's fault-injection pass.
	LowResources bool
	// OwnDriver restricts the test to file systems whose driver is ours (ext4, Btrfs): Driver
	// Verifier's low-resources simulation fails only our drivers' allocations.
	OwnDriver bool
	// Bench marks benchmarks: they run only when --only names them.
	Bench bool
}

var registry []*Test

// Register adds a test to the global registry (called from suite init functions).
func Register(t Test) {
	for _, other := range registry {
		if other.ID == t.ID || (other.Name == t.Name && other.RawBlock == t.RawBlock && other.OnlyFS == t.OnlyFS) {
			panic("duplicate test registration: " + t.ID + " (" + t.Name + ")")
		}
	}

	registry = append(registry, &t)
}

// Tests returns all registered tests in deterministic order: raw block tests first,
// then generic FS tests, then FS-specific tests, sorted by numeric ID within each group.
func Tests() []*Test {
	out := append([]*Test(nil), registry...)
	group := func(t *Test) int {
		switch {
		case t.RawBlock:
			return 0
		case t.OnlyFS == "":
			return 1
		default:
			return 2
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		gi, gj := group(out[i]), group(out[j])

		if gi != gj {
			return gi < gj
		}

		if out[i].OnlyFS != out[j].OnlyFS {
			return out[i].OnlyFS < out[j].OnlyFS
		}

		return idNum(out[i].ID) < idNum(out[j].ID)
	})

	return out
}

// idNum is the number in a test ID ("F12": 12).
func idNum(id string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))

	return n
}

// Instance is one concrete test execution for a specific (Test, Enc, FS) tuple.
type Instance struct {
	Test *Test
	Enc  enc.Layer     // never nil
	FS   fs.FileSystem // nil for RawBlock tests
}

// Name formats the instance identifier: e.g. "L3", "F1[ext4@none]", "F2[ntfs@luks]".
func (i Instance) Name() string {
	if i.FS == nil {
		if i.Test.OnlyEnc != "" {
			return i.Test.ID
		}

		return fmt.Sprintf("%s[none@%s]", i.Test.ID, i.Enc.Name())
	}

	return fmt.Sprintf("%s[%s@%s]", i.Test.ID, i.FS.Name(), i.Enc.Name())
}

// LayerLabel returns a short display label for listings ("block" or "fs").
func (i Instance) LayerLabel() string {
	if i.FS == nil {
		return "block"
	}

	return "fs"
}

// Selection specifies which (Enc x FS) combinations and tests to run.
type Selection struct {
	Encs       []enc.Layer     // encryption/block layers (e.g. none, luks)
	FS         []fs.FileSystem // file systems for FS tests (ntfs, exfat, ext4, btrfs)
	IncludeRaw bool            // include RawBlock (fs = none) tests
	Only       []string        // filter by ID, Name, or Instance Name (empty = all)
	Skip       []string        // exclude by ID, Name, or Instance Name
}

// VerifierDrivers returns the deduplicated list of kernel driver names to enable in
// Driver Verifier for the selected encryption layers and file systems.
func (s Selection) VerifierDrivers() []string {
	seen := map[string]bool{}
	var drivers []string
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			drivers = append(drivers, name)
		}
	}

	for _, e := range s.Encs {
		add(e.DriverName())
	}

	for _, f := range s.FS {
		add(f.DriverName())
	}

	return drivers
}

// Skipped records an instance omitted from execution along with the reason.
type Skipped struct {
	Instance Instance
	Why      string
}

func matchesPattern(inst Instance, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		return strings.EqualFold(p, inst.Test.ID) || strings.EqualFold(p, inst.Test.Name) || strings.EqualFold(p, inst.Name())
	})
}

// Check returns an error for a pattern of Only or Skip that names no test at all: a typo would
// otherwise run nothing, or something that was meant to be left out.
func (s Selection) Check() error {
	var insts []Instance

	for _, t := range Tests() {
		for _, e := range enc.All() {
			insts = append(insts, Instance{Test: t, Enc: e})

			for _, f := range fs.All() {
				insts = append(insts, Instance{Test: t, Enc: e, FS: f})
			}
		}
	}

	for _, p := range slices.Concat(s.Only, s.Skip) {
		if !slices.ContainsFunc(insts, func(i Instance) bool { return matchesPattern(i, []string{p}) }) {
			return fmt.Errorf("no test is called %q (wltest list --enc all --fs none,all)", p)
		}
	}

	return nil
}

// Expand expands the selection into concrete runnable instances and skipped instances.
func (s Selection) Expand(lowResources bool) ([]Instance, []Skipped) {
	var run []Instance
	var skipped []Skipped

	for _, t := range Tests() {
		if t.LowResources != lowResources {
			continue
		}

		var cands []Instance

		if t.RawBlock {
			if !s.IncludeRaw {
				continue
			}

			for _, e := range s.Encs {
				if t.OnlyEnc != "" && t.OnlyEnc != e.Name() {
					continue
				}

				cands = append(cands, Instance{Test: t, Enc: e})
			}
		} else {
			for _, f := range s.FS {
				if t.OnlyFS != "" && t.OnlyFS != f.Name() {
					continue
				}

				for _, e := range s.Encs {
					cands = append(cands, Instance{Test: t, Enc: e, FS: f})
				}
			}
		}

		for _, inst := range cands {
			if (len(s.Only) > 0 && !matchesPattern(inst, s.Only)) || matchesPattern(inst, s.Skip) || (t.Bench && len(s.Only) == 0) {
				continue
			}

			// FS-specific tests pinned to a single encryption layer (e.g. raw ext4 disk layouts)
			// are silently omitted for other layers unless explicitly requested.
			if t.OnlyFS != "" && t.OnlyEnc != "" && t.OnlyEnc != inst.Enc.Name() {
				continue
			}

			why := ""

			if t.SkipOn != nil && inst.FS != nil {
				why = t.SkipOn(inst.FS.Name(), inst.Enc.Encrypted())
			}

			switch {
			case why != "":
				skipped = append(skipped, Skipped{inst, why})
			case t.OnlyEnc != "" && t.OnlyEnc != inst.Enc.Name():
				why := t.OnlyEncWhy

				if why == "" {
					why = "requires encryption layer " + t.OnlyEnc
				}

				skipped = append(skipped, Skipped{inst, why})
			case inst.FS != nil && t.Needs != nil && !t.Needs(inst.FS.Caps()):
				skipped = append(skipped, Skipped{inst, inst.FS.Windows() + " has no " + t.NeedsWhat})
			case t.OwnDriver && !isOwnDriver(inst.FS):
				skipped = append(skipped, Skipped{inst, "Windows' own driver: the simulation fails only ours"})
			default:
				run = append(run, inst)
			}
		}
	}

	return run, skipped
}

// isOwnDriver reports whether a file system's driver is one of ours (one the harness deploys).
func isOwnDriver(f fs.FileSystem) bool {
	_, ok := f.(fs.Driver)

	return ok
}
