// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"flag"
	"os"
	"runtime/debug"
	"testing"
)

// TestMain keeps the tests' memory small, as they run next to the VM: no more than four at a time (each has images
// on the tmpfs and runs the core with the address sanitizer) unless -parallel says otherwise, and garbage
// is collected before the heap gets large.
func TestMain(m *testing.M) {
	flag.Parse()

	given := false

	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })

	if !given {
		flag.Set("test.parallel", "4")
	}

	debug.SetMemoryLimit(384 << 20)
	os.Exit(m.Run())
}
