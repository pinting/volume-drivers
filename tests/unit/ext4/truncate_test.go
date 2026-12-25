// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"encoding/binary"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	sizeRE       = regexp.MustCompile(`Size: (\d+)`)
	blockCountRE = regexp.MustCompile(`Blockcount: (\d+)`)
)

// readSizes returns a file's size and how many sectors it has.
func readSizes(t *testing.T, img, path string) (int, int) {
	t.Helper()

	out := showInode(t, img, path)
	size, sectors := sizeRE.FindStringSubmatch(out), blockCountRE.FindStringSubmatch(out)

	if size == nil || sectors == nil {
		t.Fatalf("no sizes of %s:\n%s", path, out)
	}

	sizeNumber, _ := strconv.Atoi(size[1])
	sectorNumber, _ := strconv.Atoi(sectors[1])

	return sizeNumber, sectorNumber
}

// TestTruncateToSameSize: blocks that were allocated past a file's end (for data that's still in the cache, say) go
// when the file is cut to the size that it has, as on Linux.
func TestTruncateToSameSize(t *testing.T) {
	walker := buildWalker(t)
	img := createImage(t, "32M", "-b", "4096", "-I", "256", "-O", "^inline_data")

	runEntries(t, walker, img,
		"create empty 644", "falloc empty 0 3000000 1",
		"create short 644", "write short 0 5000 7", "falloc short 0 3000000 1",
		"create kept 644", "falloc kept 0 1048576 1",
		"commit",
		"trunc empty 0", "trunc short 5000",
	)

	checkImage(t, img, "after cutting files to their size")

	for _, want := range []struct {
		path    string
		size    int
		sectors int
	}{
		{path: "/empty", size: 0, sectors: 0},
		{path: "/short", size: 5000, sectors: 16},
		{path: "/kept", size: 0, sectors: 2048},
	} {
		size, sectors := readSizes(t, img, want.path)

		if size != want.size || sectors != want.sectors {
			t.Errorf("%s: size %d, %d sectors, expected %d and %d", want.path, size, sectors, want.size, want.sectors)
		}
	}
}

// TestBlockMapZeros: a file with a block map that was made longer gets its blocks, as zeros, for a mapping that is
// written through; past its end it gets none.
func TestBlockMapZeros(t *testing.T) {
	const size = 3000000

	walker := buildWalker(t)
	img := createImage(t, "32M", "-t", "ext3", "-b", "1024")

	runEntries(t, walker, img, "create f 644", "write f 0 5000 7", "trunc f 3000000", "falloc f 5000 2995000 9")

	out := runEntries(t, walker, img, "try falloc f 0 3100000 9")

	if !strings.Contains(out, "UNSUPP") {
		t.Errorf("blocks past the end of a block-mapped file:\n%s", out)
	}

	checkImage(t, img, "with the zeros")

	want := make([]byte, size)

	copy(want, createPattern(7, 0, 5000))

	got := walkImage(t, walker, 512, img)["f"]

	if got == nil || got.Content != crcOf(want) {
		t.Errorf("the file reads wrong: %+v", got)
	}

	_, sectors := readSizes(t, img, "/f")

	if sectors < size/512 {
		t.Errorf("the file has holes: %d sectors", sectors)
	}
}

// TestEmptyPointerBlocks: on a full volume, a block map gets a block for its pointers (they may use what is held back)
// and then none for the data. The pointer block has to go again, at once or, where it was left behind, with the file:
// without a pointer in it, it looks like a hole.
func TestEmptyPointerBlocks(t *testing.T) {
	walker := buildWalker(t)

	for _, blockSize := range []int{1024, 4096} {
		t.Run(strconv.Itoa(blockSize), func(t *testing.T) {
			img := createImage(t, "32M", "-t", "ext3", "-b", strconv.Itoa(blockSize), "-m", "0")

			writeOnFull(t, walker, img, blockSize)

			// what an older driver left: an empty indirect block, and one in the double indirect block
			plantPointerBlocks(t, img, blockSize)

			_, sectors := readSizes(t, img, "/b")

			if sectors != 3*blockSize/512 {
				t.Fatalf("the file didn't get its empty pointer blocks: %d sectors", sectors)
			}

			runEntries(t, walker, img, "unlink b")
			checkImage(t, img, "after deleting the file with them")
		})
	}
}

// writeOnFull fills the volume and tries to write to file a, which must get no blocks. It leaves an empty file b.
func writeOnFull(t *testing.T, walker, img string, blockSize int) {
	t.Helper()

	entries := []string{"create a 644", "create b 644", "create fill 644", "trunc a 20000000", "trunc b 20000000"}
	at := 0

	for size := 4 << 20; size >= blockSize; size /= 2 {
		for range 8 {
			entries = append(entries, fmt.Sprintf("try write fill %d %d 1", at, size))
			at += size
		}
	}

	for i := range 40 {
		entries = append(entries, fmt.Sprintf("try write a %d %d 5", 12*blockSize+i*400000, blockSize))
	}

	out := runEntries(t, walker, img, append(entries, "commit")...)

	if !strings.Contains(out, "NOSPC") {
		t.Fatalf("the volume didn't get full:\n%s", getTail(out))
	}

	checkImage(t, img, "with the volume full")

	_, sectors := readSizes(t, img, "/a")

	if sectors != 0 {
		t.Errorf("refused writes left %d sectors behind", sectors)
	}

	runEntries(t, walker, img, "unlink fill", "unlink a", "commit")
}

// plantPointerBlocks gives file b an empty indirect block, and a double indirect block with an empty one in it.
func plantPointerBlocks(t *testing.T, img string, blockSize int) {
	t.Helper()

	free := strings.Fields(runCommand(t, "debugfs", "-R", "ffb 3", img))

	var blocks []int64

	for _, word := range free[len(free)-3:] {
		block, err := strconv.ParseInt(word, 10, 64)

		if err != nil {
			t.Fatal(err)
		}

		blocks = append(blocks, block)
	}

	double := make([]byte, blockSize)

	binary.LittleEndian.PutUint32(double[8:], uint32(blocks[2]))
	writeAt(t, img, blocks[0]*int64(blockSize), make([]byte, blockSize))
	writeAt(t, img, blocks[1]*int64(blockSize), double)
	writeAt(t, img, blocks[2]*int64(blockSize), make([]byte, blockSize))
	runCommand(t, "debugfs", "-w", "-R", fmt.Sprintf("sif /b block[IND] %d", blocks[0]), img)
	runCommand(t, "debugfs", "-w", "-R", fmt.Sprintf("sif /b block[DIND] %d", blocks[1]), img)
	exec.Command("e2fsck", "-fy", img).Run() // (the bitmap and the counts)
	checkImage(t, img, "with empty pointer blocks")
}
