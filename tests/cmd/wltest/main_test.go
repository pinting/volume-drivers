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

// leftOut contains the basic tests for Windows' own filesystems on a normal disk, as these don't
// use any of our code.
var leftOut = []string{
	"F1[ntfs@none]", "F2[ntfs@none]", "F4[ntfs@none]", "F5[ntfs@none]",
	"F1[exfat@none]", "F2[exfat@none]", "F4[exfat@none]",
}

func TestSelection(t *testing.T) {
	for _, test := range []struct {
		args    string
		raw     bool
		encs    []string
		fs      []string
		drivers []string
		minimum int // minimum number of instances
	}{
		{
			args:    "--enc luks --fs none",
			raw:     true,
			encs:    []string{"luks"},
			drivers: []string{"winluks.sys"},
			minimum: 13,
		},
		{
			args:    "--enc none --fs ext4",
			encs:    []string{"none"},
			fs:      []string{"ext4"},
			drivers: []string{"winext4.sys"},
			minimum: 20,
		},
		{
			args:    "--enc luks --fs ext4",
			encs:    []string{"luks"},
			fs:      []string{"ext4"},
			drivers: []string{"winluks.sys", "winext4.sys"},
			minimum: 15,
		},
		{
			args:    "--enc all,luks --fs btrfs,none,all",
			raw:     true,
			encs:    []string{"luks", "none"},
			fs:      []string{"btrfs", "exfat", "ext4", "ntfs"},
			drivers: []string{"winluks.sys", "btrfs.sys", "winext4.sys"},
			minimum: 100,
		},
	} {
		selected := mustSelect(t, test.args)
		encs, systems := getNames(selected.Encs), getNames(selected.FS)

		if selected.IncludeRaw != test.raw || !slices.Equal(encs, test.encs) || !slices.Equal(systems, test.fs) {
			t.Errorf("%s: raw %v, layers %v, file systems %v", test.args, selected.IncludeRaw, encs, systems)
		}

		if drivers := selected.VerifierDrivers(); !slices.Equal(drivers, test.drivers) {
			t.Errorf("%s: drivers %v, want %v", test.args, drivers, test.drivers)
		}

		if instances, _ := selected.Expand(false); len(instances) < test.minimum {
			t.Errorf("%s: %d tests, want at least %d", test.args, len(instances), test.minimum)
		}
	}
}

func TestSelectionOnly(t *testing.T) {
	instances, _ := mustSelect(t, "--enc all --fs ext4 --only E12,F2[ext4@none]").Expand(false)

	if names := getNames(instances); !slices.Equal(names, []string{"F2[ext4@none]", "E12[ext4@none]"}) {
		t.Fatalf("got %v", names)
	}
}

func TestSelectionUnknown(t *testing.T) {
	for _, args := range []string{"--enc rot13", "--fs fat", "--only F2,F999", "--skip F2[ntfs@rot13]"} {
		if _, err := parseFlags("list", strings.Fields(args)).selection(); err == nil {
			t.Errorf("%s: no error", args)
		}
	}
}

// TestQueueCoversEverything checks that the parts in tests/queue.txt include every test other than
// the benchmarks, for each filesystem and layer that it supports. Those for low resources also have
// to be run with Driver Verifier.
func TestQueueCoversEverything(t *testing.T) {
	plain, verified := listQueue(t)
	all := mustSelect(t, "--enc all --fs none,all")
	instances, _ := all.Expand(false)
	low, _ := all.Expand(true)

	for _, name := range getNames(instances) {
		if !slices.Contains(plain, name) && !slices.Contains(leftOut, name) {
			t.Errorf("no part runs %s", name)
		}
	}

	for _, name := range getNames(low) {
		if !slices.Contains(verified, name) {
			t.Errorf("no part runs %s", name)
		}
	}
}

// listQueue returns the tests that are run without Driver Verifier, and those for which it makes
// allocations fail.
func listQueue(t *testing.T) ([]string, []string) {
	queue, err := os.ReadFile("../../queue.txt")

	if err != nil {
		t.Fatal(err)
	}

	var plain, verified []string

	for _, line := range strings.Split(string(queue), "\n") {
		fields := strings.Split(line, "|")

		if strings.HasPrefix(line, "#") || len(fields) != 4 {
			continue
		}

		selected := mustSelect(t, fields[3])

		if strings.Contains(fields[3], "--verifier") {
			low, _ := selected.Expand(true)
			verified = append(verified, getNames(low)...)
		} else {
			instances, _ := selected.Expand(false)
			plain = append(plain, getNames(instances)...)
		}
	}

	return plain, verified
}

func mustSelect(t *testing.T, args string) harness.Selection {
	t.Helper()

	selected, err := parseFlags("list", strings.Fields(args)).selection()

	if err != nil {
		t.Fatal(err)
	}

	return selected
}

func getNames[T interface{ Name() string }](list []T) []string {
	var names []string

	for _, entry := range list {
		names = append(names, entry.Name())
	}

	return names
}
