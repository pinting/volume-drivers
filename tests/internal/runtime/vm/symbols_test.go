// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSymbolName(t *testing.T) {
	if f := os.Getenv("SYMBOLIZE"); f != "" {
		b, _ := os.ReadFile(f)

		t.Log(nameFunctions(string(b), os.Getenv("DIST")))
	}

	dist := filepath.Join(t.TempDir(), "none")

	if got := nameFunctions("btrfs+0x35f27 nt!x+0x12", dist); got != "btrfs+0x35f27 nt!x+0x12" {
		t.Errorf("without a driver: %s", got)
	}
}
