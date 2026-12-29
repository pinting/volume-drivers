// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package pattern

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

// The expected values are from the previous version of the suite in Python, which had been compared
// with the guest tools (blktest and fsx) in the VM. The model on the host has to match exactly what
// these write.

func sum(b []byte) string {
	h := sha256.Sum256(b)

	return hex.EncodeToString(h[:])
}

func TestBytes(t *testing.T) {
	if got := sum(Bytes(20261202, 77, 100003)); got != "66c89d6528f79f5ac927fd567c3ce8410515deae84533ce1194306207999b71a" {
		t.Errorf("Bytes: %s", got)
	}

	if got := U64(5, 9); got != 16628301680004908858 {
		t.Errorf("U64: %d", got)
	}
}

func TestBlock(t *testing.T) {
	var gens []uint64

	for i := 0; i < 3; i++ {
		gens = append(gens, 0, 1, 2, 3, Trimmed, 7)
	}

	if got := sum(Block(42, 1000, gens)); got != "4ef71e4fc28412211a5b1bb4314adbebfbc9e5b3546ea29e130a25f483c16d18" {
		t.Errorf("Block: %s", got)
	}
}

func TestSchedule(t *testing.T) {
	s := NewSchedule(1234, 64<<20, 4096, 200, 128, 10)
	g := s.Replay(7)
	var parts []string

	for _, x := range g {
		parts = append(parts, fmt.Sprint(x))
	}

	if got := sum([]byte(strings.Join(parts, ","))); got != "f9e0a1d177854b07c6ba99a537c5f1c199b7648c4a58cb484a1b23094eeff1ad" {
		t.Errorf("Replay: %s", got)
	}

	w, tr := s.Epoch(3)
	want := []Extent{{5006, 48}, {4424, 6}, {3037, 40}, {15906, 46}, {15025, 21}}

	for i, x := range want {
		if w[i] != x {
			t.Errorf("Epoch 3 write %d: %v, want %v", i, w[i], x)
		}
	}

	if len(w) != 114 || len(tr) != 1 || tr[0] != (Extent{5739, 7}) {
		t.Errorf("Epoch 3: %d writes, trims %v", len(w), tr)
	}
}

func TestJournal(t *testing.T) {
	want := []int{28915, 647, 73020, 175433, 3738, 176939, 1571737, 62395, 4951, 169106, 104650, 4043, 193947, 3070454,
		72418, 4784, 91552, 105738, 465}

	for k := 1; k < 20; k++ {
		if got := journalSize(7, k); got != want[k-1] {
			t.Errorf("journalSize(7, %d) = %d, want %d", k, got, want[k-1])
		}
	}

	if ops := scheduleStep(4); len(ops) != 2 || ops[1].op != 'R' {
		t.Errorf("journalSchedule(4) = %v", ops)
	}
}

// journalLog returns the log for the first n operations, and the resulting files.
func journalLog(seed uint64, n int) (log string, files map[string]string, next journalOp) {
	var acks []journalOp

	for k := 0; ; k++ {
		for _, op := range scheduleStep(k) {
			if len(acks) == n {
				files, config := replayJournal(seed, acks)

				if config != nil {
					files["config.dat"] = hash(config)
				}

				return log, files, op
			}

			acks = append(acks, op)
			log += fmt.Sprintf("%c %d\r\n", op.op, op.k)
		}
	}
}

// TestJournalCheck checks power cuts at any point. Everything in the log has to be there, and only
// the operation in progress can have a different result.
func TestJournalCheck(t *testing.T) {
	const seed = 7

	for n := range 60 {
		log, files, next := journalLog(seed, n)
		check := func(what string, wrong int, split bool, change func(got map[string]string)) {
			t.Helper()

			got := maps.Clone(files)

			change(got)

			problems, acks, err := CheckJournal(seed, log+"F 9", got, split) // add an incomplete line

			if err != nil || acks != n || len(problems) != wrong {
				t.Errorf("%d operations, then %c: %s: %d acknowledged, %v, %v", n, next.op, what, acks, err, problems)
			}
		}

		check("as acknowledged", 0, false, func(map[string]string) {})
		check("the next one half done", 0, false, func(got map[string]string) {
			if next.op != 'R' {
				got[next.target()] = "torn"
			}

			got["config.tmp"] = "torn"
		})

		check("a file too many", 1, false, func(got map[string]string) { got["f999999.bin"] = "x" })
		check("config.dat torn", 1, true, func(got map[string]string) { got["config.dat"] = "torn" })

		if next.op == 'R' {
			pending := hash(journalConfig(seed, next.k))

			check("replaced", 0, false, func(got map[string]string) { got["config.dat"] = pending })

			half := func(got map[string]string) { delete(got, "config.dat"); got["config.tmp"] = pending }

			check("replaced halfway, where that may be", 0, true, half)

			if files["config.dat"] != "" {
				check("replaced halfway", 1, false, half)
			}
		} else if files["config.dat"] != "" {
			check("no config.dat", 1, true, func(got map[string]string) { delete(got, "config.dat") })
		}

		names := slices.DeleteFunc(slices.Sorted(maps.Keys(files)), func(f string) bool { return f == next.target() || f == "config.dat" })

		if len(names) > 0 {
			check("a lost file", 1, false, func(got map[string]string) { delete(got, names[0]) })
			check("a file with other contents", 1, false, func(got map[string]string) { got[names[len(names)-1]] = "x" })
		}
	}

	if _, _, err := CheckJournal(seed, "F 0\r\nF 2\r\n", nil, false); err == nil {
		t.Error("a log with a gap passes")
	}
}
