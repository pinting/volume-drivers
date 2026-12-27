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
	walker := buildWalker(t)
	img := createImage(t, "32M", "-b", "1024", "-O", "dir_index")

	runCommand(t, "tune2fs", "-E", "hash_alg=legacy", img)

	ends := strings.Fields(oneHash)
	stem := "d/" + strings.Repeat("a", 240)
	entries := []string{"mkdir d 755"}

	for _, end := range ends {
		entries = append(entries, "create "+stem+end+" 644")
	}

	runEntries(t, walker, img, entries...)
	checkImage(t, img, "with the names in")
	checkOneHashIndex(t, walker, img, stem, len(ends))

	entries = nil

	for i, k := range rand.New(rand.NewSource(1)).Perm(len(ends)) {
		if i%2 == 0 {
			entries = append(entries, fmt.Sprintf("rename %s%s d/n%d", stem, ends[k], i), fmt.Sprintf("unlink d/n%d", i))
		} else {
			entries = append(entries, "unlink "+stem+ends[k])
		}
	}

	runEntries(t, walker, img, append(entries, "unlink d")...)
	checkImage(t, img, "with the names out")
}

// checkOneHashIndex: all names are listed, and the index has more than one level.
func checkOneHashIndex(t *testing.T, walker, img, stem string, want int) {
	t.Helper()

	// (the walker lists each directory twice, at once and an entry per call: both must agree)
	listed := 0

	for path := range walkImage(t, walker, 512, img) {
		if strings.HasPrefix(path, stem) {
			listed++
		}
	}

	if listed != want {
		t.Fatalf("%d of %d names are listed", listed, want)
	}

	out := runCommand(t, "debugfs", "-R", "htree /d", img)

	if !strings.Contains(out, "Indirect levels: 1") && !strings.Contains(out, "Indirect levels: 2") {
		t.Fatalf("the index has a single level:\n%s", out[:min(len(out), 600)])
	}
}

// createFolders makes empty files in folders below a new source folder for mkfs.
func createFolders(t *testing.T, folders, files []string) string {
	t.Helper()

	source := t.TempDir()

	for _, folder := range folders {
		if err := os.MkdirAll(filepath.Join(source, folder), 0o755); err != nil {
			t.Fatal(err)
		}

		for _, name := range files {
			writeFile(t, filepath.Join(source, folder, name), nil)
		}
	}

	return source
}

// listNumbered returns a name with each number below count.
func listNumbered(name string, count int) []string {
	var names []string

	for i := range count {
		names = append(names, fmt.Sprintf("%s%d", name, i))
	}

	return names
}

// TestListingWhileGrowing lists a small directory in two goes and fills it in between, so that it
// gets a block of its own or an index: a name that was there all along comes once, not twice.
func TestListingWhileGrowing(t *testing.T) {
	walker := buildWalker(t)

	for _, v := range []struct {
		name     string
		features string
		files    int
	}{
		{name: "block", features: "^inline_data", files: 60},
		{name: "inline", features: "inline_data", files: 8},
		{name: "no index", features: "^dir_index", files: 60},
	} {
		t.Run(v.name, func(t *testing.T) {
			files := listNumbered("f", v.files)
			source := createFolders(t, []string{"d"}, files)
			img := createImage(t, "16M", "-b", "4096", "-O", v.features, "-d", source)
			entries := []string{fmt.Sprintf("list d %d", v.files/2)}

			for _, name := range listNumbered("new", 400) {
				entries = append(entries, "create d/"+name+" 644")
			}

			checkListed(t, runEntries(t, walker, img, append(entries, "list d 0")...), files)
			checkImage(t, img, "after filling the directory")
		})
	}
}

// checkListed: no name is listed twice, and none of the files is missing.
func checkListed(t *testing.T, out string, files []string) {
	t.Helper()

	times := map[string]int{}

	for line := range strings.Lines(out) {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "listed "); ok {
			times[name]++
		}
	}

	var found problems

	for name, n := range times {
		if n > 1 {
			found.add("%s is listed %d times", name, n)
		}
	}

	for _, name := range files {
		if times[name] == 0 {
			found.add("%s is missing", name)
		}
	}

	found.report(t)
}

// TestDamagedNotEmpty removes a directory whose block can't be read: it has files, for all anyone
// knows, so it isn't removed as an empty one.
func TestDamagedNotEmpty(t *testing.T) {
	walker := buildWalker(t)

	for _, features := range []string{"metadata_csum", "^metadata_csum", "^metadata_csum,^dir_index"} {
		t.Run(features, func(t *testing.T) {
			img := createImage(t, "16M", "-b", "4096", "-O", features)

			runEntries(t, walker, img, "mkdir d 755", "create d/file 644", "mkdir e 755")

			// (after debugfs' own line)
			words := strings.Fields(runCommand(t, "debugfs", "-R", "blocks /d", img))
			block, err := strconv.ParseInt(words[len(words)-1], 10, 64)

			if err != nil {
				t.Fatal(err)
			}

			writeAt(t, img, block*4096+4, []byte{3, 0}) // ("."'s record length)

			// (its exit code tells of the damage, too)
			script := writeScript(t, img+".script", "try unlink d", "try unlink e")
			out, _, _ := runWalker(walker, nil, "-w", img, "run", script)

			if !strings.Contains(out, "try 1 CORRUPT") || !strings.Contains(out, "try 2 OK") {
				t.Fatalf("removing the damaged directory and a good one: %s", out)
			}
		})
	}
}

// TestFullInlineDirs moves files between directories kept in their inodes when no block is
// left: a directory that needs one now fails the whole rename, not its second half.
func TestFullInlineDirs(t *testing.T) {
	walker := buildWalker(t)

	// (only mkfs makes inline directories: the core gives a new one its block)
	source := createFolders(t, listNumbered("i", 8), []string{"x", "y"})
	img := createImage(t, "16M", "-b", "4096", "-m", "0", "-O", "inline_data", "-N", "2048", "-d", source)

	if out := showInode(t, img, "/i0"); !strings.Contains(out, "0x10000000") {
		t.Fatalf("mkfs didn't make an inline directory:\n%s", out)
	}

	runEntries(t, walker, img, "create fill 644", "create block 644", "write block 0 4096 9", "commit")
	runEntries(t, walker, img, listFillEntries(8<<20, 4096)...)
	checkRefused(t, walker, img, "rename i0/x i1/moved")

	// one block comes back: room for one of the two directories
	runEntries(t, walker, img, "unlink block", "commit")
	checkRefused(t, walker, img, "rename i2/x i3/moved")

	after := walkImage(t, walker, 512, img)

	for _, i := range []int{0, 2} {
		if after[fmt.Sprintf("i%d/x", i)] == nil || after[fmt.Sprintf("i%d/moved", i+1)] != nil {
			t.Errorf("the failed rename of i%d/x changed something", i)
		}
	}
}

// checkRefused: there isn't room for an operation, which leaves the volume consistent.
func checkRefused(t *testing.T, walker, img, operation string) {
	t.Helper()

	out := runEntries(t, walker, img, "try "+operation)

	if !strings.Contains(out, "NOSPC") {
		t.Fatalf("there is room for %s:\n%s", operation, out)
	}

	checkImage(t, img, "after a refused "+operation)
}

// TestFreedSpace deletes a file that took all the space of a volume, and at once does what needs
// a block of its own: until the deletion can't be undone by a crash its blocks aren't free yet,
// which must cost time, not a "disk full" with an empty disk.
func TestFreedSpace(t *testing.T) {
	walker := buildWalker(t)
	base := createImage(t, "16M", "-b", "1024", "-m", "0")
	long := "d/" + strings.Repeat("n", 240)
	target := strings.Repeat("t", 200)
	entries := []string{"mkdir d 755", "mkdir dir 755", "create x 644", "create fill 644"}

	for _, letter := range []string{"a", "b", "c"} { // d's block is full then
		entries = append(entries, "create d/"+strings.Repeat(letter, 240)+" 644")
	}

	runEntries(t, walker, base, append(entries, listFillEntries(8<<20, 1024)...)...)

	for name, operation := range map[string]string{
		"create":           "create " + long + " 644",
		"rename":           "rename x " + long,
		"link":             "link x " + long,
		"xattr":            "setxattr x user.big 700 7",
		"file to symlink":  "mksym x " + target,
		"directory to one": "mksym dir " + target,
	} {
		t.Run(name, func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")

			copyFile(t, base, img)
			checkRefused(t, walker, img, operation)

			out := runEntries(t, walker, img, "unlink fill", "try "+operation)

			if !strings.Contains(out, "OK") {
				t.Errorf("right after the space was freed:\n%s", out)
			}

			checkImage(t, img, "in the freed space")
		})
	}
}

// TestWritesIntoOwnBlocks writes here and there into blocks that a file got when there was space,
// on a volume that is full since: a cached write there was accepted long before it reaches the core,
// so none may fail for want of a block for the extent tree.
func TestWritesIntoOwnBlocks(t *testing.T) {
	const blocks = 3000

	walker := buildWalker(t)

	for _, blockSize := range []int{1024, 4096} {
		t.Run(strconv.Itoa(blockSize), func(t *testing.T) {
			img := createImage(t, "64M", "-b", strconv.Itoa(blockSize), "-m", "0")
			entries := []string{"create own 644", fmt.Sprintf("falloc own 0 %d 0", blocks*blockSize), "create fill 644"}
			entries = append(entries, listFillEntries(32<<20, blockSize)...)

			// (small files and directories take what file data may not)
			for i := range 200 {
				entries = append(entries,
					fmt.Sprintf("try mkdir dir%d 755", i),
					fmt.Sprintf("try create s%d 644", i),
					fmt.Sprintf("try write s%d 0 %d 1", i, blockSize),
				)
			}

			runEntries(t, walker, img, append(entries, "commit")...)

			entries = nil

			for i := 0; i < blocks; i += 2 {
				entries = append(entries, fmt.Sprintf("try write own %d %d 5", i*blockSize, blockSize))
			}

			refused := strings.Count(runEntries(t, walker, img, entries...), "NOSPC")

			if refused > 0 {
				t.Errorf("%d of %d writes into the file's own blocks failed", refused, len(entries))
			}

			checkImage(t, img, "with the volume full")
		})
	}
}

// TestWritesWhileFreedBlocksWait writes into files' own blocks while the blocks of a large deleted file wait for a
// commit: they count as free, but nothing can have them yet. New data once took what is kept for the extent trees
// then, and a file whose tree couldn't be written made the whole volume read-only.
func TestWritesWhileFreedBlocksWait(t *testing.T) {
	const (
		files     = 400
		blockSize = 4096
	)

	walker := buildWalker(t)
	img := createImage(t, "64M", "-m", "0")

	var entries []string

	// (one extent more than there is room for in the inode, so that a block holds them)
	for i := range files {
		entries = append(entries, fmt.Sprintf("create own%d 644", i))

		for k := range 5 {
			entries = append(entries, fmt.Sprintf("falloc own%d %d %d 0", i, k*10*blockSize, 2*blockSize))
		}
	}

	entries = append(entries, "create large 644")
	entries = append(entries, listFillEntries(64<<20, blockSize)...)

	for i := range entries {
		entries[i] = strings.Replace(entries[i], " fill ", " large ", 1)
	}

	runEntries(t, walker, img, append(entries, "commit")...)

	entries = []string{"unlink large", "create new 644"}

	for i := range files {
		entries = append(entries, fmt.Sprintf("try falloc new %d %d 0", 2*i*blockSize, blockSize))

		for k := range 5 {
			entries = append(entries, fmt.Sprintf("write own%d %d %d 5", i, k*10*blockSize, 2*blockSize))
		}
	}

	runEntries(t, walker, img, append(entries, "commit")...)
	checkImage(t, img, "after the writes")
}
