package main

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputeSimilarityHashDeterministic(t *testing.T) {
	h1 := ComputeSimilarityHash("WinLUKS", "driver/io.c", 10, 20, "int a = 1;\nreturn a;\n", "Linux", "drivers/md/dm-crypt.c", 50, 60, "int a = 1;\nreturn a;\n")
	h2 := ComputeSimilarityHash("WinLUKS", "driver/io.c", 10, 20, "int a = 1;\r\nreturn a;\r\n", "Linux", "drivers/md/dm-crypt.c", 50, 60, "int a = 1;\nreturn a;\n")
	if h1 != h2 {
		t.Fatalf("expected CRLF/LF normalized hashes to match: %s vs %s", h1, h2)
	}
	if len(h1) != 64 {
		t.Fatalf("expected 64-char SHA-256 hex digest, got len=%d (%s)", len(h1), h1)
	}

	h3 := ComputeSimilarityHash("WinLUKS", "driver/io.c", 11, 21, "int a = 1;\nreturn a;\n", "Linux", "drivers/md/dm-crypt.c", 50, 60, "int a = 1;\nreturn a;\n")
	if h1 == h3 {
		t.Fatalf("expected different line ranges to yield different hashes")
	}

	h4 := ComputeSimilarityHash("WinLUKS", "driver/io.c", 10, 20, "int a = 2;\nreturn a;\n", "Linux", "drivers/md/dm-crypt.c", 50, 60, "int a = 1;\nreturn a;\n")
	if h1 == h4 {
		t.Fatalf("expected different code slices to yield different hashes")
	}
}

func TestMergeSimilaritiesCSVNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	tFile := filepath.Join(dir, "tgt.c")
	rFile := filepath.Join(dir, "ref.c")
	if err := os.WriteFile(tFile, []byte("int foo(void) {\n    return 42;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rFile, []byte("int bar(void) {\n    return 42;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	makeReport := func(tCommit, rCommit string) []PairReport {
		tgt := &Project{
			Name:       "WinLUKS",
			Root:       dir,
			CommitHash: tCommit,
			LicStr:     "LGPL-2.1-or-later",
			Lic:        LicLGPL21Plus,
			ByPath: map[string]*SourceFile{
				tFile: {Path: tFile, RelPath: "tgt.c", SPDXRaw: "LGPL-2.1-or-later"},
			},
		}
		ref := &Project{
			Name:       "Linux",
			Root:       dir,
			CommitHash: rCommit,
			LicStr:     "GPL-2.0-only",
			Lic:        LicGPL2Only,
			ByPath: map[string]*SourceFile{
				rFile: {Path: rFile, RelPath: "ref.c", SPDXRaw: "GPL-2.0-only"},
			},
		}
		return []PairReport{
			{
				Pair: AuditPair{Target: tgt, Ref: ref, ProjCompat: CompatConflict},
				Matches: []Match{
					{
						TPath:        tFile,
						RPath:        rFile,
						T1:           1,
						T2:           3,
						R1:           1,
						R2:           3,
						SimTokens:    30,
						Stats:        VerifyStats{Verdict: VVerbatim, ExactPct: 90, ContentPct: 85, LitPct: 100, IDExactPct: 50, IDMapPct: 100, CallExact: 0, CallTotal: 0},
						EffTargetLic: LicLGPL21Plus,
						EffRefLic:    LicGPL2Only,
						Compat:       CompatConflict,
					},
				},
			},
		}
	}

	csvPath := filepath.Join(dir, "similarities.csv")

	// 1. Initial merge writes 1 row with empty review.
	res1, err := MergeSimilaritiesCSV(csvPath, makeReport("aaaa1111", "bbbb2222"))
	if err != nil {
		t.Fatalf("initial merge failed: %v", err)
	}
	if res1.Added != 1 || res1.ExistingPreserved != 0 || res1.UnreviewedTotal != 1 || res1.TotalRows != 1 {
		t.Fatalf("unexpected initial sync result: %+v", res1)
	}

	// Simulate a reviewer filling in the review column for row 1.
	f, err := os.Open(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := csv.NewReader(f).ReadAll()
	f.Close()
	if err != nil || len(recs) != 2 {
		t.Fatalf("expected 2 CSV records (header+row), got %d, err=%v", len(recs), err)
	}
	reviewCol := len(CSVHeaders) - 2
	okayCol := len(CSVHeaders) - 1
	if recs[0][reviewCol] != "review" || recs[1][reviewCol] != "" {
		t.Fatalf("expected empty review column, got hdr=%q val=%q", recs[0][reviewCol], recs[1][reviewCol])
	}
	if recs[0][okayCol] != "okay" || recs[1][okayCol] != "" {
		t.Fatalf("expected empty okay column, got hdr=%q val=%q", recs[0][okayCol], recs[1][okayCol])
	}
	recs[1][reviewCol] = "FALSE_POSITIVE: trivial return statement"
	recs[1][okayCol] = "true"
	if err := writeCSVAtomic(csvPath, recs[0], recs[1:]); err != nil {
		t.Fatal(err)
	}

	// 2. Re-running with the same similarity and same commits must NOT overwrite the review or okay value.
	res2, err := MergeSimilaritiesCSV(csvPath, makeReport("aaaa1111", "bbbb2222"))
	if err != nil {
		t.Fatalf("second merge failed: %v", err)
	}
	if res2.Added != 0 || res2.ExistingPreserved != 1 || res2.ReviewedTotal != 1 || res2.OkayTrueTotal != 1 || res2.OkayFalseTotal != 0 || res2.UnreviewedTotal != 0 {
		t.Fatalf("unexpected idempotent sync result: %+v", res2)
	}

	// 3. Re-running with a new target_commit must append a second row without overwriting row 1.
	res3, err := MergeSimilaritiesCSV(csvPath, makeReport("cccc3333", "bbbb2222"))
	if err != nil {
		t.Fatalf("third merge failed: %v", err)
	}
	if res3.Added != 1 || res3.ExistingPreserved != 0 || res3.TotalRows != 2 || res3.ReviewedTotal != 1 || res3.OkayTrueTotal != 1 || res3.UnreviewedTotal != 1 {
		t.Fatalf("unexpected new-commit sync result: %+v", res3)
	}

	unrev, total, err := ReadUnreviewedCSV(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(unrev) != 1 || unrev[0].Key.TargetCommit != "cccc3333" {
		t.Fatalf("unexpected unreviewed rows: total=%d unrev=%+v", total, unrev)
	}

	// Confirm row 1 review and okay are still completely intact.
	rawBytes, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawBytes), "FALSE_POSITIVE: trivial return statement,true") {
		t.Fatalf("existing review/okay was overwritten or lost:\n%s", string(rawBytes))
	}

	// 4. Mark row 2 as actual copied code (okay=false) and confirm counts.
	f2, err := os.Open(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	recs2, err := csv.NewReader(f2).ReadAll()
	f2.Close()
	if err != nil || len(recs2) != 3 {
		t.Fatalf("expected 3 CSV records, got %d, err=%v", len(recs2), err)
	}
	recs2[2][reviewCol] = "TRUE_POSITIVE: copied logic"
	recs2[2][okayCol] = "false"
	if err := writeCSVAtomic(csvPath, recs2[0], recs2[1:]); err != nil {
		t.Fatal(err)
	}
	res4, err := MergeSimilaritiesCSV(csvPath, makeReport("cccc3333", "bbbb2222"))
	if err != nil {
		t.Fatal(err)
	}
	if res4.ReviewedTotal != 2 || res4.OkayTrueTotal != 1 || res4.OkayFalseTotal != 1 || res4.UnreviewedTotal != 0 {
		t.Fatalf("unexpected okay=true/false counts: %+v", res4)
	}
}

func TestResolveGitCommit(t *testing.T) {
	nonGitDir, err := os.MkdirTemp("/tmp", "audit-nongit-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(nonGitDir)

	if got := ResolveGitCommit(nonGitDir); got != "unknown" {
		t.Fatalf("expected unknown for non-git dir, got %q", got)
	}
	if got := ResolveGitCommit("."); len(got) != 40 {
		t.Fatalf("expected 40-char commit hash for repo dir, got %q", got)
	}
}

func TestParseLicenseConjunctiveAndDual(t *testing.T) {
	cases := []struct {
		raw  string
		want LicenseKind
	}{
		{"GPL-2.0 OR BSD-2-Clause", LicPermissive},
		{"GPL-2.0-only AND BSD-3-Clause", LicGPL2Only},
		{"GPL-2.0-or-later AND MIT", LicGPL2Plus},
		{"LGPL-2.1-or-later WITH cryptsetup-OpenSSL-exception", LicLGPL21Plus},
		{"GPL-2.0 WITH Linux-syscall-note", LicGPL2Only},
		{"Apache-2.0 WITH LLVM-exception", LicPermissive},
	}
	for _, tc := range cases {
		if got := ParseLicense(tc.raw); got != tc.want {
			t.Errorf("ParseLicense(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestBatchSourceFiles(t *testing.T) {
	files := []SourceFile{
		{Path: "a.c", Size: 6},
		{Path: "b.c", Size: 6},
		{Path: "c.c", Size: 20},
		{Path: "d.c", Size: 3},
		{Path: "e.c", Size: 3},
	}
	batches := batchSourceFiles(files, 2, 10)
	if len(batches) != 4 {
		t.Fatalf("expected 4 batches, got %d: %+v", len(batches), batches)
	}
	total := 0
	for _, b := range batches {
		total += len(b)
	}
	if total != len(files) {
		t.Fatalf("expected %d files total across batches, got %d", len(files), total)
	}
}
