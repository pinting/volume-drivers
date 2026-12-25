// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"os"
	"os/exec"
	"slices"
	"testing"
)

// Sparse files whose blocks lie further from each other than the volume is large: where a
// block of one is wanted is calculated from the block before it, and may be outside of the
// volume (which once gave blocks of bigalloc volumes a wrong place in their cluster).

const (
	farFiles  = 4
	farWrites = 400
	farBlocks = 200000 // a file is of up to so many KiB
)

func TestFarWrites(t *testing.T) {
	walker := buildWalker(t)

	for _, p := range []struct {
		name    string
		options []string
	}{
		{name: "default"},
		{name: "1k", options: []string{"-b", "1024"}},
		{name: "ext3", options: []string{"-t", "ext3", "-b", "1024"}},
		{name: "bigalloc", options: []string{"-O", "bigalloc", "-C", "16384"}},
		{name: "bigalloc64k", options: []string{"-O", "bigalloc", "-C", "65536"}},
		{name: "bigalloc1k", options: []string{"-b", "1024", "-O", "bigalloc", "-C", "4096"}},
	} {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()

			for seed := range int64(6) {
				img := createImage(t, "48M", p.options...)

				checkFarWrites(t, walker, img, seed)
				os.Remove(img)
			}
		})
	}
}

// checkFarWrites writes blocks of 1 KiB here and there. The contents of each are known, so that blocks that share a
// place show.
func checkFarWrites(t *testing.T, walker, img string, seed int64) {
	t.Helper()

	var entries []string

	random := rand.New(rand.NewSource(seed))
	written := make([]map[int]int, farFiles) // for each file: the seed of the block at a KiB

	for i := range written {
		written[i] = map[int]int{}
		entries = append(entries, fmt.Sprintf("create f%d 644", i))
	}

	for i := range farWrites {
		file, at := random.Intn(farFiles), random.Intn(farBlocks)

		if random.Intn(3) == 0 {
			at = random.Intn(400)
		}

		written[file][at] = i + 1
		entries = append(entries, fmt.Sprintf("write f%d %d 1024 %d", file, at*1024, i+1))
	}

	runEntries(t, walker, img, entries...)
	checkImage(t, img, fmt.Sprintf("seed %d", seed))

	for i, blocks := range written {
		if err := checkBlocks(img, fmt.Sprintf("f%d", i), blocks); err != nil {
			t.Fatalf("seed %d: f%d: %v", seed, i, err)
		}
	}
}

// checkBlocks has debugfs read a file, and compares the KiB that were written (place: seed). The file is of
// up to 200 MiB, so it's read as it comes, not into memory.
func checkBlocks(img, name string, blocks map[int]int) error {
	cmd := exec.Command("debugfs", "-R", "cat "+name, img)
	out, err := cmd.StdoutPipe()

	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	defer cmd.Wait()
	defer out.Close() // (first, so that debugfs ends)

	in := bufio.NewReaderSize(out, 1<<20)
	block := make([]byte, 1024)
	at := 0 // in KiB

	for _, k := range slices.Sorted(maps.Keys(blocks)) {
		if _, err := io.CopyN(io.Discard, in, int64(k-at)*1024); err != nil {
			return fmt.Errorf("it ends before %d: %w", k*1024, err)
		}

		if _, err := io.ReadFull(in, block); err != nil {
			return fmt.Errorf("it ends in the KiB at %d: %w", k*1024, err)
		}

		if !bytes.Equal(block, createPattern(uint32(blocks[k]), int64(k)*1024, 1024)) {
			return fmt.Errorf("wrong contents in the KiB at %d", k*1024)
		}

		at = k + 1
	}

	return nil
}
