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

// readSizes returns the size of a file and its number of sectors.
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

// TestTruncateToSameSize checks that truncating a file to its current size frees any blocks
// allocated beyond the end, for example for data that's still in the cache. Linux does the same.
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

// TestBlockMapZeros checks that a file with a block map which has been extended gets zeroed blocks
// when they're needed for writing through a mapping, but not beyond the end of the file.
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

// TestLastBlockOfMap writes around the end of what a block map can hold. With blocks of 8 KiB or
// more the pointers would reach further than block numbers of 32 bits, so there the limit is
// 2^32 - 1 blocks. The block after that must be refused, without leaving anything behind.
func TestLastBlockOfMap(t *testing.T) {
	walker := buildWalker(t)

	for _, blockSize := range []int64{1024, 4096, 16384, 65536} {
		t.Run(strconv.FormatInt(blockSize, 10), func(t *testing.T) {
			img := createImage(t, "128M", "-t", "ext3", "-b", strconv.FormatInt(blockSize, 10))
			per := blockSize / 4
			blocks := min(12+per+per*per+per*per*per, 1<<32-1)

			for _, op := range []string{"write f %d 1000 5", "falloc f %d 1000 0", "trunc f %d"} {
				out := runEntries(t, walker, img, "create f 644", "try "+fmt.Sprintf(op, blocks*blockSize+1), "try unlink f")

				if !strings.Contains(out, "FBIG") && !strings.Contains(out, "file too big") {
					t.Errorf("%s one block too far:\n%s", op, out)
				}

				checkImage(t, img, op)
			}
		})
	}
}

// TestEmptyPointerBlocks tests a full volume where a block map gets a block for its pointers, which
// can use the reserved space, but then there isn't one for the data. The pointer block has to be
// freed again, either immediately or, if it was left behind, along with the file. As it doesn't
// contain any pointers it looks like a hole.
func TestEmptyPointerBlocks(t *testing.T) {
	walker := buildWalker(t)

	for _, blockSize := range []int{1024, 4096} {
		t.Run(strconv.Itoa(blockSize), func(t *testing.T) {
			img := createImage(t, "32M", "-t", "ext3", "-b", strconv.Itoa(blockSize), "-m", "0")

			writeOnFull(t, walker, img, blockSize)

			// Older versions of the driver left behind an empty indirect block, and one in the double
			// indirect block.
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

// writeOnFull fills the volume and tries to write to file a, which mustn't get any blocks. It also
// creates an empty file b.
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

// plantPointerBlocks adds an empty indirect block to file b, and a double indirect block that
// contains an empty one.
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
	exec.Command("e2fsck", "-fy", img).Run() // fix the bitmap and the counters
	checkImage(t, img, "with empty pointer blocks")
}
