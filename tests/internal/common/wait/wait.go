// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package wait polls for conditions that nothing announces: a guest's processes, disks and
// volumes, QEMU's state.
package wait

import "time"

// Until calls done until it returns true, every interval, and reports whether it did before
// timeout was over. done is called at least once.
func Until(timeout, interval time.Duration, done func() bool) bool {
	for deadline := time.Now().Add(timeout); ; time.Sleep(interval) {
		if done() {
			return true
		}

		if !time.Now().Add(interval).Before(deadline) {
			return false
		}
	}
}

// Tries calls try up to n times, interval apart, until it succeeds; returns the last error.
func Tries(n int, interval time.Duration, try func() error) (err error) {
	for i := 0; i < n; i++ {
		if i > 0 {
			time.Sleep(interval)
		}

		if err = try(); err == nil {
			return nil
		}
	}

	return err
}
