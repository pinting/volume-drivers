// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package dotenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")

	if err := loadFile(path); err != nil {
		t.Errorf("without a file: %v", err)
	}

	t.Setenv("DOTENV_KEPT", "environment")
	t.Setenv("DOTENV_NEW", "") // gets restored at the end of the test
	os.Unsetenv("DOTENV_NEW")

	write := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("# a comment\n\nDOTENV_KEPT=file\n#DOTENV_NEW=comment\nDOTENV_NEW=/a=b\n")

	if err := loadFile(path); err != nil {
		t.Fatal(err)
	}

	if got := os.Getenv("DOTENV_KEPT"); got != "environment" {
		t.Errorf("a variable of the environment: got %q", got)
	}

	if got := os.Getenv("DOTENV_NEW"); got != "/a=b" {
		t.Errorf("a variable of the file: got %q", got)
	}

	write("DOTENV_NEW\n")

	if loadFile(path) == nil {
		t.Error("a line without a value is accepted")
	}
}
