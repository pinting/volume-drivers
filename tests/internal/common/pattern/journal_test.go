// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package pattern

import (
	"fmt"
	"strings"
	"testing"
)

// A power cut inside the replace of step 9 (step 4's acknowledged): config.dat gone,
// config.tmp whole. Fine where the file system can split a replace (NTFS), a lost
// operation where it can't (ext4).
func TestJournalCheckSplitReplace(t *testing.T) {
	const seed = 77
	var acks []journalOp
	var ack strings.Builder
	ack.WriteString("START 77\r\n")
	for k := 0; k <= 9; k++ {
		for _, op := range journalSchedule(k) {
			if k == 9 && op.op == 'R' {
				break
			}
			acks = append(acks, op)
			fmt.Fprintf(&ack, "%c %d\r\n", op.op, op.k)
		}
	}
	files, config := journalReplay(seed, acks)
	if config == nil {
		t.Fatal("no replace acknowledged before step 9")
	}
	got := map[string]string{}
	for name, data := range files {
		got[name] = hexSHA(data)
	}
	got["config.tmp"] = hexSHA(Bytes(seed, 4000000+9, 100000+9))

	check := func(split bool, want int) {
		t.Helper()
		p, n, err := JournalCheck(seed, ack.String(), got, split)
		if err != nil || len(p) != want || n != len(acks) {
			t.Errorf("split %v: problems %v (want %d), acks %d of %d, err %v", split, p, want, n, len(acks), err)
		}
	}
	check(true, 0)
	check(false, 1)
	got["config.tmp"] = hexSHA([]byte("torn"))
	check(true, 1)
	got["config.dat"] = hexSHA(config)
	check(false, 0)
}
