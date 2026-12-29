// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package harness runs the integration tests for all combinations of encryption layers
// (internal/targets/enc: "none", "luks", ...) and filesystems (internal/targets/fs: "none" for raw
// block tests, "ntfs", "exfat", "ext4", ...).
//
// Each test specifies whether it's for a block layer without a filesystem (RawBlock: true), or for
// a filesystem on top of a block layer (RawBlock: false). It can also have restrictions (OnlyEnc,
// OnlyFS, Needs).
package harness

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// Test is an integration test.
type Test struct {
	ID    string // short ID that doesn't change: L1, F12, E3, B9, P1, S1
	Name  string // short name: raw-oracle, interop, ext4-automount
	Title string
	Run   func(c *Ctx)

	// RawBlock means that the test is for the encryption layer itself, without a filesystem (fs =
	// none).
	RawBlock bool

	// OnlyEnc restricts the test to one encryption layer, e.g. "luks" for tests of WinLUKS' own
	// features, or "none" for tests of partition layouts. If it's empty the test works with any layer.
	OnlyEnc    string
	OnlyEncWhy string // the reason, shown when it's skipped for the other layers (optional)

	// OnlyFS restricts the test to one filesystem, e.g. "ext4". If it's empty the test works with any
	// of them.
	OnlyFS string

	// Needs returns whether a filesystem has the features needed by this test. NeedsWhat is a
	// description of these.
	Needs     func(fs.Caps) bool
	NeedsWhat string

	// SkipOn returns why the test makes no sense for a filesystem, with or without encryption, or ""
	// if it does.
	SkipOn func(fileSystem string, encrypted bool) string

	// Reboots means that the test restarts Windows, cuts its power or makes changes to it. No other
	// test gets run in the same Windows.
	Reboots bool
	// Desktop means that the test needs Windows' desktop. Explorer only closes its handles for a disk
	// if all of the shell is running.
	Desktop bool
	// Memory is the amount of memory that the VM needs for this test in MiB, with 0 meaning
	// DefaultMemory.
	Memory int
	// LowResources means that the test only gets run while Driver Verifier makes allocations fail.
	LowResources bool
	// KeepsNTFS means that after this test, Windows might still have an NTFS volume that WinLUKS has
	// closed, see enc.ntfsLinger.
	KeepsNTFS bool
	// OwnDriver restricts the test to filesystems for which the driver is ours (ext4 and Btrfs), as
	// Driver Verifier only makes our own drivers' allocations fail.
	OwnDriver bool
	// Bench means that this is a benchmark, which only gets run if it's selected with --only.
	Bench bool
}

// allowsLayer returns whether the test can be run on an encryption layer.
func (t *Test) allowsLayer(layer enc.Layer) bool {
	return t.OnlyEnc == "" || t.OnlyEnc == layer.Name()
}

var registry []*Test

// Register adds a test. This gets called by the init functions of the suites.
func Register(t Test) {
	for _, other := range registry {
		if other.ID == t.ID || (other.Name == t.Name && other.RawBlock == t.RawBlock && other.OnlyFS == t.OnlyFS) {
			panic("duplicate test registration: " + t.ID + " (" + t.Name + ")")
		}
	}

	registry = append(registry, &t)
}

// Tests returns all tests, starting with those for raw block devices, followed by those for all
// filesystems and those for a specific one. Within each group they're sorted by the number in their
// ID.
func Tests() []*Test {
	return slices.SortedStableFunc(slices.Values(registry), func(a, b *Test) int {
		return cmp.Or(
			cmp.Compare(a.group(), b.group()),
			cmp.Compare(a.OnlyFS, b.OnlyFS),
			cmp.Compare(parseIDNumber(a.ID), parseIDNumber(b.ID)),
		)
	})
}

// group returns the position of the test's group in the order used by Tests.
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

// parseIDNumber returns the number in a test's ID, e.g. 12 for "F12".
func parseIDNumber(id string) int {
	n, _ := strconv.Atoi(strings.TrimLeft(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))

	return n
}
