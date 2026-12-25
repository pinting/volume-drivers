// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package btrfs holds the tests only Btrfs has: what Linux makes of it, Windows formatting it, its own features, arrays
// of disks, and damage.
package btrfs

import "volume-drivers.test/internal/harness"

const mib = 1 << 20

// register registers a test that only Btrfs has.
func register(t harness.Test) {
	t.OnlyFS = "btrfs"

	harness.Register(t)
}
