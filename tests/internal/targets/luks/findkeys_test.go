// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

// FindKeysIn finds the pieces wherever they are, across the boundaries of what it reads at once
// too, each once, at the offsets they have in the stream.
func TestFindKeysInAcrossChunks(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	data := make([]byte, 70<<20)

	for i := range data {
		data[i] = byte(rng.Uint32())
	}

	key := make([]byte, 32)

	for i := range key {
		key[i] = byte(0xa0 + i)
	}

	want := map[int64]int{}

	for _, at := range []int64{100, 64<<20 - 8, 64<<20 - 40, 64<<20 + 13, int64(len(data)) - 16} {
		piece := (len(want) % 2)

		copy(data[at:], key[piece*16:piece*16+16])

		want[at] = piece
	}

	found, ctx, err := FindKeysIn(bytes.NewReader(data), map[string][]byte{"k": key})

	if err != nil {
		t.Fatal(err)
	}

	got := map[int64]int{}

	for _, f := range found["k"] {
		if _, dup := got[f.Offset]; dup {
			t.Errorf("found twice at %#x", f.Offset)
		}

		got[f.Offset] = f.Piece
	}

	for at, p := range want {
		if g, ok := got[at]; !ok || g != p {
			t.Errorf("piece %d at %#x: found %v (piece %d)", p, at, ok, g)
		}
	}

	if len(got) != len(want) || len(ctx) == 0 {
		t.Errorf("found %d, want %d (context %d)", len(got), len(want), len(ctx))
	}
}
