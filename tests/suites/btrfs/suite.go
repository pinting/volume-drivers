// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package btrfs contains the tests that are specific to Btrfs: compatibility with Linux, formatting
// in Windows, features that only Btrfs has, arrays of disks, and damaged volumes.
package btrfs

import "volume-drivers.test/internal/harness"

const mib = 1 << 20

// register registers a test for Btrfs only.
func register(t harness.Test) {
	t.OnlyFS = "btrfs"

	harness.Register(t)
}
