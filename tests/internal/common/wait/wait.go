// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package wait polls for conditions that we don't get notified about, such as processes, disks and
// volumes in the guest, and the state of QEMU.
package wait

import "time"

// Until calls done at least once, and then every interval until it returns true. It returns whether
// that happened within timeout.
func Until(timeout, interval time.Duration, done func() bool) bool {
	deadline := time.Now().Add(timeout)

	for !done() {
		if !time.Now().Add(interval).Before(deadline) {
			return false
		}

		time.Sleep(interval)
	}

	return true
}

// Tries calls try up to n times, waiting for interval in between, until it succeeds. It returns the
// last error.
func Tries(n int, interval time.Duration, try func() error) error {
	err := try()

	for i := 1; i < n && err != nil; i++ {
		time.Sleep(interval)

		err = try()
	}

	return err
}
