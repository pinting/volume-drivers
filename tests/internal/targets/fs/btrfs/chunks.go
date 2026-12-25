// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
)

// Stripe is a chunk's part on one device, which holds the bytes from Start on.
type Stripe struct {
	Device int
	Start  int64 // on the device
}

// Chunk is one entry of the chunk tree.
type Chunk struct {
	Logical, Length int64
	Kind            string // METADATA|DUP, say
	Stripes         []Stripe
}

// Chunks reads the chunk tree of the file system on these devices, in the order of the chunks' addresses.
func Chunks(devices ...string) ([]Chunk, error) {
	lines, err := DumpTree("chunk", devices...)

	if err != nil {
		return nil, err
	}

	var chunks []Chunk

	for _, l := range lines {
		l = strings.TrimSpace(l)
		var n, m int
		var a, b int64
		var kind string

		if _, err := fmt.Sscanf(l, "item %d key (FIRST_CHUNK_TREE CHUNK_ITEM %d)", &n, &a); err == nil {
			chunks = append(chunks, Chunk{Logical: a})

			continue
		}

		if len(chunks) == 0 {
			continue
		}

		last := &chunks[len(chunks)-1]

		if _, err := fmt.Sscanf(l, "length %d owner %d stripe_len %d type %s", &a, &n, &b, &kind); err == nil {
			last.Length, last.Kind = a, kind
		} else if _, err := fmt.Sscanf(l, "stripe %d devid %d offset %d", &n, &m, &a); err == nil {
			last.Stripes = append(last.Stripes, Stripe{Device: m, Start: a})
		}
	}

	for _, k := range chunks {
		if k.Length == 0 || k.Kind == "" || len(k.Stripes) == 0 {
			return nil, fmt.Errorf("btrfs-progs' dump of the chunk tree isn't understood: %+v", k)
		}
	}

	return chunks, nil
}
