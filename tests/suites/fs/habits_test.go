// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"slices"
	"testing"
)

func TestFindUnknown(t *testing.T) {
	known := []string{"names: a:: c1 instead of c2", "requests: *"}

	for found, want := range map[string][]string{
		"names: a:: c1 instead of c2;":               nil,
		"names: a:: c1 instead of c2; b: error 5;":   {"names: b: error 5"},
		"requests: 14: reading; 15: reading;":        nil,
		"names: error 5;":                            {"names: error 5"},
		"others: a:: c1 instead of c2; requests: 1;": {"others: a:: c1 instead of c2", "others: requests: 1"},
	} {
		if got := findUnknown(found, known); !slices.Equal(got, want) {
			t.Errorf("%q: %q, not %q", found, got, want)
		}
	}
}
