// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"flag"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

// TestMain limits the memory used by the tests, as they run alongside the VM. Unless -parallel is
// specified it runs at most four at the same time, as each of them has images on tmpfs and runs the
// core with AddressSanitizer. It also makes the garbage collector run before the heap gets large.
func TestMain(m *testing.M) {
	flag.Parse()

	given := false

	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })

	if !given {
		flag.Set("test.parallel", "4")
	}

	debug.SetMemoryLimit(384 << 20)
	code := m.Run()

	if walkerPath != "" {
		os.RemoveAll(filepath.Dir(walkerPath))
	}

	os.Exit(code)
}
