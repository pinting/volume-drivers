// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package enc_test

import (
	"testing"

	"volume-drivers.test/internal/targets/enc"
)

func TestRegistryAndAliases(t *testing.T) {
	none, err := enc.Lookup("none")
	if err != nil || none.Encrypted() || none.Name() != "none" || none.DriverName() != "" {
		t.Fatalf("unexpected none layer: %v, err=%v", none, err)
	}
	plain, err := enc.Lookup("plain")
	if err != nil || plain.Name() != "none" {
		t.Fatalf("expected plain alias to resolve to none, got %v, err=%v", plain, err)
	}
	luksLayer, err := enc.Lookup("LUKS")
	if err != nil || !luksLayer.Encrypted() || luksLayer.DriverName() != "winluks.sys" {
		t.Fatalf("unexpected luks layer: %v, err=%v", luksLayer, err)
	}
	if _, err := enc.Lookup("unknown"); err == nil {
		t.Fatal("expected error for unknown encryption layer")
	}
}
