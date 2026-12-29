// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package pattern

import (
	"fmt"
	"maps"
	"strings"
	"testing"
)

// TestJournalCheckSplitReplace simulates a power cut during the replacement in step 9, after the
// one in step 4 has been logged. config.dat is gone and config.tmp is complete. This is fine if the
// filesystem can split a replacement (NTFS), but otherwise an operation has been lost (ext4).
func TestJournalCheckSplitReplace(t *testing.T) {
	const seed = 77
	var acks []journalOp
	var ack strings.Builder

	ack.WriteString("START 77\r\n")

	for k := 0; k <= 9; k++ {
		for _, op := range scheduleStep(k) {
			if k == 9 && op.op == 'R' {
				break
			}

			acks = append(acks, op)

			fmt.Fprintf(&ack, "%c %d\r\n", op.op, op.k)
		}
	}

	files, config := replayJournal(seed, acks)

	if config == nil {
		t.Fatal("no replace acknowledged before step 9")
	}

	got := map[string]string{}

	maps.Copy(got, files)

	got["config.tmp"] = hash(journalConfig(seed, 9))

	check := func(split bool, want int) {
		t.Helper()

		p, n, err := CheckJournal(seed, ack.String(), got, split)

		if err != nil || len(p) != want || n != len(acks) {
			t.Errorf("split %v: problems %v (want %d), acks %d of %d, err %v", split, p, want, n, len(acks), err)
		}
	}

	check(true, 0)
	check(false, 1)

	got["config.tmp"] = hash([]byte("torn"))

	check(true, 1)

	got["config.dat"] = hash(config)

	check(false, 0)
}
