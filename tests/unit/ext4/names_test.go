// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	_ "embed"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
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

// TestListingWhileGrowing lists a small directory in two goes and fills it in between, so that it
// gets a block of its own or an index: a name that was there all along comes once, not twice.
func TestListingWhileGrowing(t *testing.T) {
	walker := e4walk(t)
	for _, v := range []struct {
		name, opts string
		files      int
	}{{"block", "^inline_data", 60}, {"inline", "inline_data", 8}, {"no index", "^dir_index", 60}} {
		t.Run(v.name, func(t *testing.T) {
			dir := t.TempDir()
			img, src := filepath.Join(dir, "fs.img"), filepath.Join(dir, "src")
			if err := os.MkdirAll(filepath.Join(src, "d"), 0o755); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < v.files; i++ {
				if err := os.WriteFile(filepath.Join(src, "d", fmt.Sprintf("f%d", i)), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			run(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-O", v.opts, "-d", src, img, "16M")
			sc := []string{fmt.Sprintf("list d %d", v.files/2)}
			for i := 0; i < 400; i++ {
				sc = append(sc, fmt.Sprintf("create d/new%d 644", i))
			}
			seen := map[string]int{}
			for _, l := range strings.Split(runScript(t, walker, img, strings.Join(append(sc, "list d 0"), "\n")+"\n"), "\n") {
				if n, ok := strings.CutPrefix(l, "listed "); ok {
					seen[n]++
				}
			}
			twice := 0
			for n, times := range seen {
				if times > 1 {
					twice++
					t.Logf("%s is listed %d times", n, times)
				}
			}
			if twice > 0 {
				t.Errorf("%d names are listed more than once", twice)
			}
			for i := 0; i < v.files; i++ {
				if seen[fmt.Sprintf("f%d", i)] == 0 {
					t.Errorf("f%d is missing", i)
				}
			}
			fsck(t, img, "after filling the directory")
		})
	}
}

// TestDamagedNotEmpty removes a directory whose block can't be read: it has files, for all anyone
// knows, so it isn't removed as an empty one.
func TestDamagedNotEmpty(t *testing.T) {
	walker := e4walk(t)
	for _, opts := range []string{"metadata_csum", "^metadata_csum", "^metadata_csum,^dir_index"} {
		t.Run(opts, func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")
			run(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-O", opts, img, "16M")
			runScript(t, walker, img, "mkdir d 755\ncreate d/file 644\nmkdir e 755\n")
			// (after debugfs' own line)
			words := strings.Fields(run(t, "debugfs", "-R", "blocks /d", img))
			blk, err := strconv.ParseInt(words[len(words)-1], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(img, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			// ("."'s record length)
			if _, err := f.WriteAt([]byte{3, 0}, blk*4096+4); err != nil {
				t.Fatal(err)
			}
			f.Close()
			script := img + ".script"
			if err := os.WriteFile(script, []byte("try unlink d\ntry unlink e\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			// (its exit code tells of the damage, too)
			out, _, _ := walkerRun(walker, nil, "-w", img, "run", script)
			if !strings.Contains(out, "try 1 CORRUPT") || !strings.Contains(out, "try 2 OK") {
				t.Fatalf("removing the damaged directory and a good one: %s", out)
			}
		})
	}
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

// TestFreedSpace deletes a file that took all the space of a volume, and at once does what needs
// a block of its own: until the deletion can't be undone by a crash its blocks aren't free yet,
// which must cost time, not a "disk full" with an empty disk.
func TestFreedSpace(t *testing.T) {
	walker := e4walk(t)
	base := filepath.Join(t.TempDir(), "base.img")
	run(t, "mkfs.ext4", "-q", "-F", "-b", "1024", "-m", "0", base, "16M")
	long := func(c string) string { return "d/" + strings.Repeat(c, 240) }
	target := strings.Repeat("t", 200)
	sc := []string{"mkdir d 755", "mkdir dir 755", "create x 644", "create fill 644"}
	for _, c := range []string{"a", "b", "c"} { // d's block is full then
		sc = append(sc, "create "+long(c)+" 644")
	}
	at := 0
	for n := 8 << 20; n >= 1024; n /= 2 {
		for k := 0; k < 3; k++ {
			sc = append(sc, fmt.Sprintf("try falloc fill %d %d 0", at, n))
			at += 8 << 20
		}
	}
	runScript(t, walker, base, strings.Join(sc, "\n")+"\n")
	for name, op := range map[string]string{
		"create":           "create " + long("n") + " 644",
		"rename":           "rename x " + long("n"),
		"link":             "link x " + long("n"),
		"xattr":            "setxattr x user.big 700 7",
		"file to symlink":  "mksym x " + target,
		"directory to one": "mksym dir " + target,
	} {
		t.Run(name, func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")
			copyFile(base, img)
			if out := runScript(t, walker, img, "try "+op+"\n"); !strings.Contains(out, "NOSPC") {
				t.Fatalf("the volume isn't full:\n%s", out)
			}
			fsck(t, img, "after what the full volume refused")
			if out := runScript(t, walker, img, "unlink fill\ntry "+op+"\n"); !strings.Contains(out, "OK") {
				t.Errorf("right after the space was freed:\n%s", out)
			}
			fsck(t, img, "in the freed space")
		})
	}
}

// TestWritesIntoOwnBlocks writes here and there into blocks that a file got when there was space,
// on a volume that is full since: a cached write there was accepted long before it reaches the core,
// so none may fail for want of a block for the extent tree.
func TestWritesIntoOwnBlocks(t *testing.T) {
	walker := e4walk(t)
	for _, bs := range []int{1024, 4096} {
		t.Run(fmt.Sprint(bs), func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")
			run(t, "mkfs.ext4", "-q", "-F", "-b", fmt.Sprint(bs), "-m", "0", img, "64M")
			const blocks = 3000
			sc := []string{"create own 644", fmt.Sprintf("falloc own 0 %d 0", blocks*bs), "create fill 644"}
			at := 0
			for n := 32 << 20; n >= bs; n /= 2 {
				for k := 0; k < 3; k++ {
					sc = append(sc, fmt.Sprintf("try falloc fill %d %d 0", at, n))
					at += 32 << 20
				}
			}
			// (small files and directories take what file data may not)
			for i := 0; i < 200; i++ {
				sc = append(sc, fmt.Sprintf("try mkdir dir%d 755", i), fmt.Sprintf("try create s%d 644", i), fmt.Sprintf("try write s%d 0 %d 1", i, bs))
			}
			runScript(t, walker, img, strings.Join(append(sc, "commit"), "\n")+"\n")
			sc = nil
			for i := 0; i < blocks; i += 2 {
				sc = append(sc, fmt.Sprintf("try write own %d %d 5", i*bs, bs))
			}
			out := runScript(t, walker, img, strings.Join(sc, "\n")+"\n")
			if n := strings.Count(out, "NOSPC"); n > 0 {
				t.Errorf("%d of %d writes into the file's own blocks failed", n, len(sc))
			}
			fsck(t, img, "with the volume full")
		})
	}
}
