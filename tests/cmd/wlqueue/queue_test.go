// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"os"
	"slices"
	"testing"
)

const sampleLog = `22:33:08 ===== F4[btrfs@luks]: Flush really flushes: (31 s) no result line
22:33:29 ===== F4[btrfs@luks]: PASS (21 s, work peak 21 MiB, 22.3 GiB free)
22:33:29 ===== B2[btrfs@luks]: Windows formats Btrfs
22:34:29 ===== B2[btrfs@luks]: FAIL (60 s, work peak 1 MiB, kept in /tmp/x, 22.3 GiB free)
22:40:00 ===== E1[ext4@none]+verifier: PASS (5 s, work peak 1 MiB, 22.3 GiB free)
22:50:00 ===== B2[btrfs@luks]: PASS (61 s, work peak 1 MiB, 22.3 GiB free)
22:51:00 ===== L3: raw block oracle: blktest on every cipher
22:52:00 ===== L3: FAIL (60 s, work peak 1 MiB, 22.3 GiB free)
22:53:00 ===== L4+verifier: PASS (7 s, work peak 1 MiB, 22.3 GiB free)
22:53:00 ===== summary
F4[btrfs@luks]           PASS     21 s     21 MiB  flush
`

func TestResults(t *testing.T) {
	results := parseResults(sampleLog)
	want := []result{
		{test: "F4[btrfs@luks]", status: "PASS", at: "22:33:29", seconds: 21},
		{test: "B2[btrfs@luks]", status: "PASS", at: "22:50:00", seconds: 61, failedAt: "22:34:29"},
		{test: "E1[ext4@none]", status: "PASS", at: "22:40:00", seconds: 5},
		{test: "L3", status: "FAIL", at: "22:52:00", seconds: 60, failedAt: "22:52:00"},
		{test: "L4", status: "PASS", at: "22:53:00", seconds: 7},
	}

	if !slices.Equal(results, want) {
		t.Fatalf("got %v", results)
	}

	if seconds := sumSeconds(sampleLog); seconds != 21+60+61+5+60+7 {
		t.Fatalf("%d seconds", seconds)
	}
}

func TestPart(t *testing.T) {
	parts, err := parsePlan("# c\n\na | 5 | x | --enc luks --fs none,ext4 --skip F1\nb | 6 | y | --enc none --fs all\n")

	if err != nil || len(parts) != 2 {
		t.Fatal(parts, err)
	}

	if d := parts[0].listDrivers(); !slices.Equal(d, []string{"ext4", "luks"}) {
		t.Errorf("a tests %v", d)
	}

	if d := parts[1].listDrivers(); !slices.Equal(d, []string{"btrfs", "ext4"}) {
		t.Errorf("b tests %v", d)
	}

	if a := parts[0].withSkip([]string{"F2[ext4@luks]"}); a[len(a)-1] != "F1,F2[ext4@luks]" || parts[0].args[5] != "F1" {
		t.Errorf("skip: %v, the part's own: %v", a, parts[0].args)
	}

	if a := parts[1].withSkip([]string{"F2", "F3"}); a[len(a)-2] != "--skip" || a[len(a)-1] != "F2,F3" {
		t.Errorf("skip: %v", a)
	}

	if _, err := parsePlan("a | 5 | x | y\na | 5 | x | y\n"); err == nil {
		t.Error("two parts of the same name")
	}
}

func TestSeed(t *testing.T) {
	q, p := queue{logs: t.TempDir()}, part{name: "a"}

	if err := os.WriteFile(q.path("a.seed"), []byte("20260101"), 0o644); err != nil {
		t.Fatal(err)
	}

	if s := q.getSeed(p); s != "20260101" {
		t.Errorf("a part that goes on gets the seed %s", s)
	}

	if err := q.retire(p); err != nil {
		t.Fatal(err)
	}

	if s := q.getSeed(p); s == "20260101" || s != q.getSeed(p) {
		t.Errorf("a part that starts anew gets the seed %s, then %s", s, q.getSeed(p))
	}
}

func TestQueueFile(t *testing.T) {
	b, err := os.ReadFile("../../queue.txt")

	if err != nil {
		t.Fatal(err)
	}

	if parts, err := parsePlan(string(b)); err != nil || len(parts) == 0 {
		t.Fatal(parts, err)
	}
}
