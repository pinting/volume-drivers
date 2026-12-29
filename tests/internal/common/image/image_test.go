// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"bytes"
	"path/filepath"
	"syscall"
	"testing"
)

func blocks(t *testing.T, path string) int64 {
	var st syscall.Stat_t

	if err := syscall.Stat(path, &st); err != nil {
		t.Fatal(err)
	}

	return st.Blocks * 512
}

// TestMoveRegion checks that MoveRegion has the same result as CopyRegion, and that in the source
// it removes this region and nothing else.
func TestMoveRegion(t *testing.T) {
	const size, off, length = 40 * MiB, 1 * MiB, 38*MiB + 4096
	dir := t.TempDir()
	src, copied, moved := filepath.Join(dir, "src"), filepath.Join(dir, "copied"), filepath.Join(dir, "moved")

	if err := CreateSparse(src, size); err != nil {
		t.Fatal(err)
	}

	for i, at := range []int64{0, off, 9*MiB + 4096, 30 * MiB, off + length} { // with holes in between
		if err := WriteAt(src, at, bytes.Repeat([]byte{byte(i + 1)}, 64<<10)); err != nil {
			t.Fatal(err)
		}
	}

	if err := CopyRegion(src, off, copied, 0, length, true); err != nil {
		t.Fatal(err)
	}

	if err := MoveRegion(src, off, moved, 0, length); err != nil {
		t.Fatal(err)
	}

	a, err := HashFile(copied)

	if err != nil {
		t.Fatal(err)
	}

	b, err := HashFile(moved)

	if err != nil {
		t.Fatal(err)
	}

	if a != b {
		t.Error("the moved region isn't the copied one")
	}

	for i, at := range map[byte]int64{1: 0, 5: off + length} {
		if got, err := ReadAt(src, at, 64<<10); err != nil || !bytes.Equal(got, bytes.Repeat([]byte{i}, 64<<10)) {
			t.Errorf("what lies at %d, outside of the region, has changed (%v)", at, err)
		}
	}

	if n := blocks(t, src); n > 128<<10 {
		t.Errorf("the source still takes %d bytes", n)
	}
}
