// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"os"
	"slices"
	"strings"
	"testing"

	"volume-drivers.test/internal/harness"
)

func selectionOf(t *testing.T, args ...string) harness.Selection {
	t.Helper()

	sel, err := parseFlags("list", args).selection()

	if err != nil {
		t.Fatal(err)
	}

	return sel
}

func TestSelection(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		raw     bool
		encs    []string
		fs      []string
		drivers []string
		minimum int // instances
	}{
		{[]string{"--enc", "luks", "--fs", "none"}, true, []string{"luks"}, nil, []string{"winluks.sys"}, 13},
		{[]string{"--enc", "none", "--fs", "ext4"}, false, []string{"none"}, []string{"ext4"}, []string{"winext4.sys"}, 20},
		{[]string{"--enc", "luks", "--fs", "ext4"}, false, []string{"luks"}, []string{"ext4"}, []string{"winluks.sys", "winext4.sys"}, 15},
		{[]string{"--enc", "all,luks", "--fs", "btrfs,none,all"}, true, []string{"luks", "none"}, []string{"btrfs", "exfat", "ext4", "ntfs"},
			[]string{"winluks.sys", "btrfs.sys", "winext4.sys"}, 100},
	} {
		sel := selectionOf(t, tc.args...)
		var encs, systems []string

		for _, e := range sel.Encs {
			encs = append(encs, e.Name())
		}

		for _, f := range sel.FS {
			systems = append(systems, f.Name())
		}

		if sel.IncludeRaw != tc.raw || !slices.Equal(encs, tc.encs) || !slices.Equal(systems, tc.fs) {
			t.Errorf("%v: raw %v, layers %v, file systems %v", tc.args, sel.IncludeRaw, encs, systems)
		}

		if d := sel.VerifierDrivers(); !slices.Equal(d, tc.drivers) {
			t.Errorf("%v: drivers %v, want %v", tc.args, d, tc.drivers)
		}

		if insts, _ := sel.Expand(false); len(insts) < tc.minimum {
			t.Errorf("%v: %d tests, want at least %d", tc.args, len(insts), tc.minimum)
		}
	}
}

func TestSelectionOnly(t *testing.T) {
	insts, _ := selectionOf(t, "--enc", "all", "--fs", "ext4", "--only", "E12,F2[ext4@none]").Expand(false)
	var names []string

	for _, i := range insts {
		names = append(names, i.Name())
	}

	if !slices.Equal(names, []string{"F2[ext4@none]", "E12[ext4@none]"}) {
		t.Fatalf("got %v", names)
	}
}

func TestSelectionUnknown(t *testing.T) {
	for _, args := range [][]string{{"--enc", "rot13"}, {"--fs", "fat"}, {"--only", "F2,F999"}, {"--skip", "F2[ntfs@rot13]"}} {
		if _, err := parseFlags("list", args).selection(); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

// TestQueueCoversEverything: the parts of tests/queue.txt together run every test that isn't a benchmark, on
// every file system and layer it can run on, and the low-resources ones under Driver Verifier.
// leftOut are the basic tests on Windows' own file systems on a plain disk: nothing of ours is in them.
var leftOut = []string{"F1[ntfs@none]", "F2[ntfs@none]", "F4[ntfs@none]", "F5[ntfs@none]", "F1[exfat@none]", "F2[exfat@none]", "F4[exfat@none]"}

func TestQueueCoversEverything(t *testing.T) {
	b, err := os.ReadFile("../../queue.txt")

	if err != nil {
		t.Fatal(err)
	}

	plain, verified := map[string]bool{}, map[string]bool{}

	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, "|")

		if strings.HasPrefix(line, "#") || len(f) != 4 {
			continue
		}

		args := strings.Fields(f[3])
		sel := selectionOf(t, args...)
		insts, _ := sel.Expand(false)

		if !slices.Contains(args, "--verifier") {
			for _, i := range insts {
				plain[i.Name()] = true
			}

			continue
		}

		low, _ := sel.Expand(true)

		for _, i := range low {
			verified[i.Name()] = true
		}
	}

	all := selectionOf(t, "--enc", "all", "--fs", "none,all")
	insts, _ := all.Expand(false)

	for _, i := range insts {
		if !plain[i.Name()] && !slices.Contains(leftOut, i.Name()) {
			t.Errorf("no part runs %s", i.Name())
		}
	}

	low, _ := all.Expand(true)

	for _, i := range low {
		if !verified[i.Name()] {
			t.Errorf("no part runs %s", i.Name())
		}
	}
}
