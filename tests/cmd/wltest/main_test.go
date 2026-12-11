// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"slices"
	"testing"
)

func TestBuildSelectionCombinations(t *testing.T) {
	// 1. Pure encryption driver without FS: --enc luks --fs none
	cfg, set := parseFlags("list", []string{"--enc", "luks", "--fs", "none"})
	sel, err := buildSelection(cfg, set)
	if err != nil {
		t.Fatal(err)
	}
	if !sel.IncludeRaw || len(sel.FS) != 0 || len(sel.Encs) != 1 || sel.Encs[0].Name() != "luks" {
		t.Fatalf("pure encryption selection wrong: %+v", sel)
	}
	insts, _ := sel.Expand(false)
	if len(insts) != 13 {
		t.Fatalf("expected 13 LUKS raw-block tests, got %d", len(insts))
	}
	if drv := sel.VerifierDrivers(); !slices.Equal(drv, []string{"winluks.sys"}) {
		t.Fatalf("expected [winluks.sys], got %v", drv)
	}

	// 2. Ext4 without encryption: --enc none --fs ext4
	cfg, set = parseFlags("list", []string{"--enc", "none", "--fs", "ext4"})
	sel, err = buildSelection(cfg, set)
	if err != nil {
		t.Fatal(err)
	}
	if sel.IncludeRaw || len(sel.FS) != 1 || sel.FS[0].Name() != "ext4" || sel.Encs[0].Name() != "none" {
		t.Fatalf("ext4@none selection wrong: %+v", sel)
	}
	insts, _ = sel.Expand(false)
	if len(insts) < 20 {
		t.Fatalf("expected generic FS + E1..E15 ext4 tests, got %d", len(insts))
	}
	if drv := sel.VerifierDrivers(); !slices.Equal(drv, []string{"winext4.sys"}) {
		t.Fatalf("expected [winext4.sys], got %v", drv)
	}

	// 3. Legacy --layer fs --fs ext4 --stack plain --only E12
	cfg, set = parseFlags("list", []string{"--layer", "fs", "--fs", "ext4", "--stack", "plain", "--only", "E12"})
	sel, err = buildSelection(cfg, set)
	if err != nil {
		t.Fatal(err)
	}
	insts, _ = sel.Expand(false)
	if len(insts) != 1 || insts[0].Name() != "E12[ext4@none]" {
		t.Fatalf("legacy selection failed: got %v", insts)
	}

	// 4. Stacked encryption + ext4: --enc luks --fs ext4
	cfg, set = parseFlags("list", []string{"--enc", "luks", "--fs", "ext4"})
	sel, err = buildSelection(cfg, set)
	if err != nil {
		t.Fatal(err)
	}
	if drv := sel.VerifierDrivers(); !slices.Equal(drv, []string{"winluks.sys", "winext4.sys"}) {
		t.Fatalf("expected [winluks.sys winext4.sys], got %v", drv)
	}
}
