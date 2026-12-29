// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// TestMakeTree checks that this is the same tree as in the previous version of the suite in Python,
// i.e. it has the same names, sizes and contents.
func TestMakeTree(t *testing.T) {
	tree, err := CreateTree(filepath.Join(t.TempDir(), "tree"), 99)

	if err != nil {
		t.Fatal(err)
	}

	var keys []string

	for k := range tree {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	var b strings.Builder

	for _, k := range keys {
		b.WriteString(k + "\t" + tree[k] + "\n")
	}

	h := sha256.Sum256([]byte(b.String()))

	if got := hex.EncodeToString(h[:]); len(tree) != 257 || got != "05924eb9bfc6bf55adaf80ddf2664225d450b2dcc0094240becdb82e91c3136f" {
		t.Errorf("tree: %d files, hash %s", len(tree), got)
	}

	back, err := ReadTree(filepath.Join(filepath.Dir(filepath.Join(t.TempDir(), "x")), "tree"))

	if err == nil && len(back) != 0 {
		t.Errorf("HashTree of a missing directory: %v", back)
	}
}

func TestCompare(t *testing.T) {
	want := Tree{"a": "1", "b": "2", "dir/c": "3"}
	got := Tree{"a": "1", "b": "x", "new": "4", "tmp/d": "5", "$RECYCLE.BIN/desktop.ini": "6",
		"System Volume Information/tracking.log": "7"}

	diffs := []string{"content differs: b", "missing: dir/c", "unexpected: new"}

	if p := CompareTrees(want, got, "tmp/"); !slices.Equal(p, diffs) {
		t.Errorf("Compare: %q, want %q", p, diffs)
	}

	if p := CompareTrees(want, want); len(p) != 0 {
		t.Errorf("Compare of equal trees: %q", p)
	}
}
