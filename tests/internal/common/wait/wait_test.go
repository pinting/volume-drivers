// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package wait

import (
	"errors"
	"testing"
	"time"
)

func TestUntil(t *testing.T) {
	calls := 0

	if !Until(0, time.Hour, func() bool { calls++; return true }) || calls != 1 {
		t.Fatalf("done isn't called at least once (%d calls)", calls)
	}

	calls = 0

	if !Until(time.Minute, time.Millisecond, func() bool { calls++; return calls == 3 }) || calls != 3 {
		t.Fatalf("%d calls, want 3", calls)
	}

	t0 := time.Now()

	if Until(20*time.Millisecond, time.Millisecond, func() bool { return false }) || time.Since(t0) > 5*time.Second {
		t.Fatal("no timeout")
	}
}

func TestTries(t *testing.T) {
	calls := 0
	fail := errors.New("no")
	try := func() error {
		if calls++; calls < 3 {
			return fail
		}

		return nil
	}

	if err := Tries(2, 0, try); err != fail || calls != 2 {
		t.Fatalf("%v after %d calls", err, calls)
	}

	if err := Tries(5, 0, try); err != nil || calls != 3 {
		t.Fatalf("%v after %d calls", err, calls)
	}
}
