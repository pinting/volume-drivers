// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import "testing"

func TestInMemory(t *testing.T) {
	if ok, what := IsInMemory("/dev/shm"); !ok {
		t.Errorf("/dev/shm: %s", what)
	}

	if ok, what := IsInMemory("/usr"); ok {
		t.Errorf("/usr: %s", what)
	}
}
