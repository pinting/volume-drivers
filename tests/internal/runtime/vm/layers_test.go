// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestRemoveLayer checks that removing a layer also removes the ones based on it.
func TestRemoveLayer(t *testing.T) {
	m := &Machine{Dir: filepath.Join(t.TempDir(), "vm")}
	desktop, drivers, verifier := Layer{Name: "desktop"}, Layer{Name: "drivers"}, Layer{Name: "verifier"}

	stacks := [][]Layer{
		{desktop},
		{desktop, drivers},
		{desktop, drivers, verifier},
		{drivers},
		{drivers, verifier},
	}

	if err := os.MkdirAll(m.layerDir(), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, stack := range stacks {
		if err := os.WriteFile(m.layerFile(stack), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	check := func(want ...[]Layer) {
		t.Helper()

		var files []string

		for _, stack := range want {
			files = append(files, m.layerFile(stack))
		}

		slices.Sort(files)

		got := m.listLayers()
		slices.Sort(got)

		if !slices.Equal(got, files) {
			t.Errorf("layers: got %q, want %q", got, files)
		}
	}

	check(stacks...)
	m.removeLayer(m.layerFile(stacks[1]))
	check(stacks[0], stacks[3], stacks[4])
	m.removeLayer(m.layerFile(stacks[3]))
	check(stacks[0])
}

// TestTouchLayers checks that the top layers get deleted first, as those below can be used by
// others.
func TestTouchLayers(t *testing.T) {
	m := &Machine{Dir: filepath.Join(t.TempDir(), "vm")}
	stack := []Layer{{Name: "desktop"}, {Name: "drivers"}, {Name: "verifier"}}

	if err := os.MkdirAll(m.layerDir(), 0o755); err != nil {
		t.Fatal(err)
	}

	for i := range stack {
		if err := os.WriteFile(m.layerFile(stack[:i+1]), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	used := m.touchLayers(stack)

	if got := m.listLayers(); !slices.Equal(got, used) {
		t.Errorf("layers, the last used first: got %q, want %q", got, used)
	}
}
