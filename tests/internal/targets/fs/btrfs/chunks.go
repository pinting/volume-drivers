// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strconv"
	"strings"
)

// Stripe is a chunk's part on one device, which holds the bytes from Start on.
type Stripe struct {
	Device int
	Start  int64 // on the device
}

// Chunk is one entry of the chunk tree.
type Chunk struct {
	Logical int64
	Length  int64
	Kind    string // METADATA|DUP, say
	Stripes []Stripe
}

// ReadChunks reads the chunk tree of the file system on these devices, in the order of the chunks' addresses.
func ReadChunks(devices ...string) ([]Chunk, error) {
	items, err := dumpItems("chunk", devices...)

	if err != nil {
		return nil, err
	}

	var chunks []Chunk

	for _, item := range items {
		if item.kind != "CHUNK_ITEM" {
			continue
		}

		chunk, err := parseChunk(item)

		if err != nil {
			return nil, err
		}

		chunks = append(chunks, chunk)
	}

	return chunks, nil
}

func parseChunk(item treeItem) (Chunk, error) {
	logical, err := strconv.ParseInt(item.offset, 10, 64)

	if err != nil {
		return Chunk{}, err
	}

	chunk := Chunk{Logical: logical}

	for _, line := range item.lines {
		var stripe Stripe
		var owner, stripeLength, index int64

		line = strings.TrimSpace(line)
		_, _ = fmt.Sscanf(line, "length %d owner %d stripe_len %d type %s", &chunk.Length, &owner, &stripeLength, &chunk.Kind)

		if _, err := fmt.Sscanf(line, "stripe %d devid %d offset %d", &index, &stripe.Device, &stripe.Start); err == nil {
			chunk.Stripes = append(chunk.Stripes, stripe)
		}
	}

	if chunk.Length == 0 || chunk.Kind == "" || len(chunk.Stripes) == 0 {
		return Chunk{}, fmt.Errorf("btrfs-progs' dump of the chunk tree isn't understood: %+v", chunk)
	}

	return chunk, nil
}
