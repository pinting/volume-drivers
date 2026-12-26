// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"slices"
	"testing"
)

func TestParseMemory(t *testing.T) {
	text := "ffffe48461be4030: 0x0000000101500003 0xffffe4845f000e10\r\nffffe48461be4040: 0x0000000000000000\r\n"
	want := []uint64{0x0000000101500003, 0xffffe4845f000e10, 0}

	if got := parseMemory(text); !slices.Equal(got, want) {
		t.Errorf("parseMemory: got %x, want %x", got, want)
	}

	if got := parseMemory("Cannot access memory\r\n"); len(got) != 0 {
		t.Errorf("parseMemory without memory: got %x", got)
	}
}
