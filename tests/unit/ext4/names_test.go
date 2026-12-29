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

// oneHash contains endings which result in the same hash (ext4's "legacy" one) when added to a name of 240 times "a".
//
//go:embed testdata/one_hash.txt
var oneHash string

// TestOneHash creates files in an indexed directory whose names all have the same hash, more than
// fit into one index block. It then renames and deletes them, and each has to be found regardless
// of where it is.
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

// checkOneHashIndex checks that all names are listed and that the index has more than one level.
func checkOneHashIndex(t *testing.T, walker, img, stem string, want int) {
	t.Helper()

	// e4walk lists each directory twice, in a single call and with one entry per call, and the results
	// have to be the same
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

// createFolders creates empty files in directories below a new source directory for mkfs.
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

// listNumbered returns this name followed by each of the numbers below count.
func listNumbered(name string, count int) []string {
	var names []string

	for i := range count {
		names = append(names, fmt.Sprintf("%s%d", name, i))
	}

	return names
}

// TestListingWhileGrowing reads a small directory in two steps and adds files in between, so that
// it gets its own block or an index. A name that has always been there must be returned once rather
// than twice.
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

// checkListed checks that no name is listed twice and that no file is missing.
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

// TestDamagedNotEmpty tries to delete a directory whose block can't be read. As we don't know
// whether there are any files in it, it mustn't be treated as empty.
func TestDamagedNotEmpty(t *testing.T) {
	walker := buildWalker(t)

	for _, features := range []string{"metadata_csum", "^metadata_csum", "^metadata_csum,^dir_index"} {
		t.Run(features, func(t *testing.T) {
			img := createImage(t, "16M", "-b", "4096", "-O", features)

			runEntries(t, walker, img, "mkdir d 755", "create d/file 644", "mkdir e 755")

			// skip the first line, which is from debugfs itself
			words := strings.Fields(runCommand(t, "debugfs", "-R", "blocks /d", img))
			block, err := strconv.ParseInt(words[len(words)-1], 10, 64)

			if err != nil {
				t.Fatal(err)
			}

			writeAt(t, img, block*4096+4, []byte{3, 0}) // length of the record for "."

			// the exit code is also affected by the corruption
			script := writeScript(t, img+".script", "try unlink d", "try unlink e")
			out, _, _ := runWalker(walker, nil, "-w", img, "run", script)

			if !strings.Contains(out, "try 1 CORRUPT") || !strings.Contains(out, "try 2 OK") {
				t.Fatalf("removing the damaged directory and a good one: %s", out)
			}
		})
	}
}

// TestFullInlineDirs moves files between directories stored in their inodes, when there are no free
// blocks. If one of the directories now needs a block the whole rename has to fail, rather than
// just the second half.
func TestFullInlineDirs(t *testing.T) {
	walker := buildWalker(t)

	// only mkfs creates inline directories, as the core always allocates a block for a new one
	source := createFolders(t, listNumbered("i", 8), []string{"x", "y"})
	img := createImage(t, "16M", "-b", "4096", "-m", "0", "-O", "inline_data", "-N", "2048", "-d", source)

	if out := showInode(t, img, "/i0"); !strings.Contains(out, "0x10000000") {
		t.Fatalf("mkfs didn't make an inline directory:\n%s", out)
	}

	runEntries(t, walker, img, "create fill 644", "create block 644", "write block 0 4096 9", "commit")
	runEntries(t, walker, img, listFillEntries(8<<20, 4096)...)
	checkRefused(t, walker, img, "rename i0/x i1/moved")

	// Free a single block, which is enough for one of the two directories.
	runEntries(t, walker, img, "unlink block", "commit")
	checkRefused(t, walker, img, "rename i2/x i3/moved")

	after := walkImage(t, walker, 512, img)

	for _, i := range []int{0, 2} {
		if after[fmt.Sprintf("i%d/x", i)] == nil || after[fmt.Sprintf("i%d/moved", i+1)] != nil {
			t.Errorf("the failed rename of i%d/x changed something", i)
		}
	}
}

// checkRefused checks that an operation fails because of a lack of space, and that the volume is
// still consistent.
func checkRefused(t *testing.T, walker, img, operation string) {
	t.Helper()

	out := runEntries(t, walker, img, "try "+operation)

	if !strings.Contains(out, "NOSPC") {
		t.Fatalf("there is room for %s:\n%s", operation, out)
	}

	checkImage(t, img, "after a refused "+operation)
}

// TestFreedSpace deletes a file that was using all of the space on a volume, and immediately does
// something that needs a new block. The file's blocks can't be reused until a crash can no longer
// undo the deletion. This is allowed to take time, but not to fail with "disk full" when the disk
// is empty.
func TestFreedSpace(t *testing.T) {
	walker := buildWalker(t)
	base := createImage(t, "16M", "-b", "1024", "-m", "0")
	long := "d/" + strings.Repeat("n", 240)
	target := strings.Repeat("t", 200)
	entries := []string{"mkdir d 755", "mkdir dir 755", "create x 644", "create fill 644"}

	for _, letter := range []string{"a", "b", "c"} { // after this the block for d is full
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

// TestWritesIntoOwnBlocks writes to random places in blocks that a file already owns, on a volume
// that has become full since. A cached write gets accepted long before it reaches the core, so none
// of these can be allowed to fail because there's no block for the extent tree.
func TestWritesIntoOwnBlocks(t *testing.T) {
	const blocks = 3000

	walker := buildWalker(t)

	for _, blockSize := range []int{1024, 4096} {
		t.Run(strconv.Itoa(blockSize), func(t *testing.T) {
			img := createImage(t, "64M", "-b", strconv.Itoa(blockSize), "-m", "0")
			entries := []string{"create own 644", fmt.Sprintf("falloc own 0 %d 0", blocks*blockSize), "create fill 644"}
			entries = append(entries, listFillEntries(32<<20, blockSize)...)

			// small files and directories can use space that isn't available for file data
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

// TestWritesWhileFreedBlocksWait writes to files' own blocks while the blocks of a large deleted
// file are waiting for a commit. These count as free but can't be used yet. In this situation new
// data used to take the blocks reserved for extent trees. If the tree of a file then couldn't be
// written the whole volume became read-only.
func TestWritesWhileFreedBlocksWait(t *testing.T) {
	const (
		files     = 400
		blockSize = 4096
	)

	walker := buildWalker(t)
	img := createImage(t, "64M", "-m", "0")

	var entries []string

	// one extent more than fits into the inode, so that the tree needs a block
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
