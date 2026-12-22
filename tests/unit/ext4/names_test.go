// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	_ "embed"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Endings that give names of 240 times "a" and one of them the same hash (ext4's "legacy").
//
//go:embed testdata/one_hash.txt
var oneHash string

// TestOneHash fills an indexed directory with names of one hash, more than one index block
// has room for, and renames and removes them all: each must be found wherever it is.
func TestOneHash(t *testing.T) {
	walker := e4walk(t)
	img := filepath.Join(t.TempDir(), "fs.img")
	run(t, "mkfs.ext4", "-q", "-F", "-b", "1024", "-O", "dir_index", img, "32M")
	run(t, "tune2fs", "-E", "hash_alg=legacy", img)
	ends := strings.Fields(oneHash)
	stem := "d/" + strings.Repeat("a", 240)
	sc := []string{"mkdir d 755"}
	for _, e := range ends {
		sc = append(sc, "create "+stem+e+" 644")
	}
	runScript(t, walker, img, strings.Join(sc, "\n")+"\n")
	fsck(t, img, "with the names in")
	// (the walker lists each directory twice, at once and an entry per call: both must agree)
	n := 0
	for p := range walkImage(t, walker, 512, img) {
		if strings.HasPrefix(p, stem) {
			n++
		}
	}
	if n != len(ends) {
		t.Fatalf("%d of %d names are listed", n, len(ends))
	}
	if out := run(t, "debugfs", "-R", "htree /d", img); !strings.Contains(out, "Indirect levels: 1") && !strings.Contains(out, "Indirect levels: 2") {
		t.Fatalf("the index has a single level:\n%s", tail(out[:min(len(out), 600)]))
	}

	sc = nil
	for i, j := range rand.New(rand.NewSource(1)).Perm(len(ends)) {
		if i%2 == 0 {
			sc = append(sc, fmt.Sprintf("rename %s%s d/n%d", stem, ends[j], i), fmt.Sprintf("unlink d/n%d", i))
		} else {
			sc = append(sc, "unlink "+stem+ends[j])
		}
	}
	runScript(t, walker, img, strings.Join(append(sc, "unlink d"), "\n")+"\n")
	fsck(t, img, "with the names out")
}

// TestFullInlineDirs moves files between directories kept in their inodes when no block is
// left: a directory that needs one now fails the whole rename, not its second half.
func TestFullInlineDirs(t *testing.T) {
	walker := e4walk(t)
	dir := t.TempDir()
	img, src := filepath.Join(dir, "fs.img"), filepath.Join(dir, "src")
	// (only mkfs makes inline directories: the core gives a new one its block)
	for i := 0; i < 8; i++ {
		d := filepath.Join(src, fmt.Sprintf("i%d", i))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"x", "y"} {
			if err := os.WriteFile(filepath.Join(d, n), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	run(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-m", "0", "-O", "inline_data", "-N", "2048", "-d", src, img, "16M")
	if out := run(t, "debugfs", "-R", "stat /i0", img); !strings.Contains(out, "0x10000000") {
		t.Fatalf("mkfs didn't make an inline directory:\n%s", out)
	}
	runScript(t, walker, img, "create fill 644\ncreate block 644\nwrite block 0 4096 9\ncommit\n")
	// everything that is free goes to one file, in pieces of falling sizes
	var sc []string
	at := 0
	for n := 8 << 20; n >= 4096; n /= 2 {
		for k := 0; k < 3; k++ {
			sc = append(sc, fmt.Sprintf("try falloc fill %d %d 0", at, n))
			at += 8 << 20
		}
	}
	runScript(t, walker, img, strings.Join(sc, "\n")+"\n")
	full := runScript(t, walker, img, "try rename i0/x i1/moved\n")
	if !strings.Contains(full, "NOSPC") {
		t.Fatalf("the volume isn't full:\n%s", full)
	}
	fsck(t, img, "after a rename without a free block")
	// one block comes back: room for one of the two directories
	runScript(t, walker, img, "unlink block\ncommit\n")
	one := runScript(t, walker, img, "try rename i2/x i3/moved\n")
	if !strings.Contains(one, "NOSPC") {
		t.Fatalf("there was room for both directories:\n%s", one)
	}
	fsck(t, img, "after a rename with one free block")
	after := walkImage(t, walker, 512, img)
	for _, i := range []int{0, 2} {
		if after[fmt.Sprintf("i%d/x", i)] == nil || after[fmt.Sprintf("i%d/moved", i+1)] != nil {
			t.Errorf("the failed rename of i%d/x changed something", i)
		}
	}
}
