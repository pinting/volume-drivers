// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness_test

import (
	"slices"
	"testing"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"

	_ "volume-drivers.test/internal/targets/fs/exfat"
	_ "volume-drivers.test/internal/targets/fs/ext4"
	_ "volume-drivers.test/internal/targets/fs/ntfs"
)

func mustEnc(t *testing.T, name string) enc.Layer {
	t.Helper()
	l, err := enc.Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func mustFS(t *testing.T, name string) fs.FileSystem {
	t.Helper()
	f, err := fs.Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSelectionOrthogonalMatrix(t *testing.T) {
	harness.Register(harness.Test{ID: "T_RAW", Name: "raw-enc", RawBlock: true, OnlyEnc: "luks"})
	harness.Register(harness.Test{ID: "T_FS_ANY", Name: "fs-any"})
	harness.Register(harness.Test{ID: "T_FS_LUKS", Name: "fs-luks", OnlyEnc: "luks"})
	harness.Register(harness.Test{ID: "T_EXT4_ONLY", Name: "ext4-only", OnlyFS: "ext4", OnlyEnc: "none"})
	harness.Register(harness.Test{ID: "T_LOWRES", Name: "lowres", LowResources: true})

	noneEnc := mustEnc(t, "none")
	luksEnc := mustEnc(t, "luks")
	ntfsFS := mustFS(t, "ntfs")
	ext4FS := mustFS(t, "ext4")

	// 1. Pure encryption without any FS (enc=luks, fs=none)
	sel := harness.Selection{Encs: []enc.Layer{luksEnc}, IncludeRaw: true}
	run, _ := sel.Expand(false)
	var names []string
	for _, i := range run {
		names = append(names, i.Name())
	}
	if !slices.Equal(names, []string{"T_RAW"}) {
		t.Fatalf("pure encryption selection: got %v, want [T_RAW]", names)
	}
	if d := sel.VerifierDrivers(); !slices.Equal(d, []string{"winluks.sys"}) {
		t.Fatalf("pure encryption verifier drivers: got %v", d)
	}

	// 2. FS without encryption (enc=none, fs=ext4)
	sel = harness.Selection{Encs: []enc.Layer{noneEnc}, FS: []fs.FileSystem{ext4FS}}
	run, skipped := sel.Expand(false)
	names = nil
	for _, i := range run {
		names = append(names, i.Name())
	}
	if !slices.Equal(names, []string{"T_FS_ANY[ext4@none]", "T_EXT4_ONLY[ext4@none]"}) {
		t.Fatalf("ext4@none selection: got %v", names)
	}
	if len(skipped) != 1 || skipped[0].Instance.Name() != "T_FS_LUKS[ext4@none]" {
		t.Fatalf("ext4@none skipped: got %v", skipped)
	}
	if d := sel.VerifierDrivers(); !slices.Equal(d, []string{"winext4.sys"}) {
		t.Fatalf("ext4@none verifier drivers: got %v", d)
	}

	// 3. Encryption + FS stacked (enc=luks, fs=ntfs,ext4)
	sel = harness.Selection{Encs: []enc.Layer{luksEnc}, FS: []fs.FileSystem{ntfsFS, ext4FS}}
	run, _ = sel.Expand(false)
	names = nil
	for _, i := range run {
		names = append(names, i.Name())
	}
	want := []string{"T_FS_ANY[ntfs@luks]", "T_FS_ANY[ext4@luks]", "T_FS_LUKS[ntfs@luks]", "T_FS_LUKS[ext4@luks]"}
	if !slices.Equal(names, want) {
		t.Fatalf("luks x (ntfs,ext4) selection: got %v, want %v", names, want)
	}
	if d := sel.VerifierDrivers(); !slices.Equal(d, []string{"winluks.sys", "winext4.sys"}) {
		t.Fatalf("stacked verifier drivers: got %v", d)
	}

	// 4. Legacy @plain alias matches @none instances
	sel = harness.Selection{Encs: []enc.Layer{noneEnc}, FS: []fs.FileSystem{ext4FS}, Only: []string{"T_FS_ANY[ext4@plain]"}}
	run, _ = sel.Expand(false)
	if len(run) != 1 || run[0].Name() != "T_FS_ANY[ext4@none]" {
		t.Fatalf("@plain alias match failed: got %v", run)
	}
}
