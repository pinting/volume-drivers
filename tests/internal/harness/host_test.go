// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWrittenToday(t *testing.T) {
	ledger := filepath.Join(t.TempDir(), "written.json")
	day := time.Date(2026, 12, 24, 23, 0, 0, 0, time.UTC)
	put := func(date string, start int64) {
		if err := os.WriteFile(ledger, []byte(fmt.Sprintf(`{"Day":%q,"Start":%d}`, date, start)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// the day's first look: from here on it counts
	if n := countWrittenToday(ledger, day); n != 0 {
		t.Errorf("a new ledger: %d", n)
	}

	const before = 5 << 30

	if countWritten() > before {
		put("2026-12-24", countWritten()-before)

		if n := countWrittenToday(ledger, day.Add(time.Hour/2)); n < before || n > before+1<<30 {
			t.Errorf("5 GiB later: %d", n)
		}

		if n := countWrittenToday(ledger, day.Add(2*time.Hour)); n > 1<<30 {
			t.Errorf("the next day: %d", n)
		}
	}

	// a counter that is lower than at the day's start: the host has restarted since
	put("2026-12-24", 1<<62)

	if n := countWrittenToday(ledger, day); n != 0 {
		t.Errorf("after a restart: %d", n)
	}
}
