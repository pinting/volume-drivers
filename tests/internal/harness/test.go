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
	"cmp"
	"slices"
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
	// KeepsNTFS marks tests after which Windows may keep an NTFS volume that WinLUKS has closed (see
	// enc.ntfsLinger).
	KeepsNTFS bool
	// OwnDriver restricts the test to file systems whose driver is ours (ext4, Btrfs): Driver
	// Verifier's low-resources simulation fails only our drivers' allocations.
	OwnDriver bool
	// Bench marks benchmarks: they run only when --only names them.
	Bench bool
}

// allowsLayer reports whether the test may run on an encryption layer.
func (t *Test) allowsLayer(layer enc.Layer) bool {
	return t.OnlyEnc == "" || t.OnlyEnc == layer.Name()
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
	return slices.SortedStableFunc(slices.Values(registry), func(a, b *Test) int {
		return cmp.Or(
			cmp.Compare(a.group(), b.group()),
			cmp.Compare(a.OnlyFS, b.OnlyFS),
			cmp.Compare(parseIDNumber(a.ID), parseIDNumber(b.ID)),
		)
	})
}

// group is where the test comes in the order of Tests.
func (t *Test) group() int {
	switch {
	case t.RawBlock:
		return 0
	case t.OnlyFS == "":
		return 1
	default:
		return 2
	}
}

// parseIDNumber is the number in a test ID ("F12": 12).
func parseIDNumber(id string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))

	return n
}
