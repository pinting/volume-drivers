// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"volume-drivers.test/internal/common/image"
)

// Tests for quota limits. e2fsprogs can't set these, so we write them directly to the entry in the
// user quota file. In the v2r1 format this is a tree with blocks of 1 KiB and four levels, one for
// each byte of the ID. The leaves have a header of 16 bytes followed by entries of 72 bytes. The
// core has to refuse anything that would exceed the limits, and keep the usage correct, which is
// checked by e2fsck.

const quotaBlock = 1024

// quotaFile is an image's quota file for users.
type quotaFile struct {
	img       string
	blocks    []int64 // blocks of the file in order
	blockSize int64
}

func openQuotaFile(t *testing.T, img string) *quotaFile {
	t.Helper()

	var blocks []int64

	for _, word := range strings.Fields(runCommand(t, "debugfs", "-R", "blocks <3>", img)) {
		block, err := strconv.ParseInt(word, 10, 64)

		if err == nil {
			blocks = append(blocks, block)
		}
	}

	size := regexp.MustCompile(`Block size:\s+(\d+)`).FindStringSubmatch(runCommand(t, "dumpe2fs", "-h", img))

	if size == nil || len(blocks) == 0 {
		t.Fatal("no block size or quota file blocks")
	}

	blockSize, _ := strconv.ParseInt(size[1], 10, 64)

	return &quotaFile{img: img, blocks: blocks, blockSize: blockSize}
}

// getOffset returns the offset in the image of a block of the quota file.
func (q *quotaFile) getOffset(number uint32) int64 {
	position := int64(number) * quotaBlock

	return q.blocks[position/q.blockSize]*q.blockSize + position%q.blockSize
}

func (q *quotaFile) readBlock(t *testing.T, number uint32) []byte {
	t.Helper()

	block, err := image.ReadAt(q.img, q.getOffset(number), quotaBlock)

	if err != nil {
		t.Fatal(err)
	}

	return block
}

// setQuotaLimits sets the hard limits for a user ID, i.e. the number of blocks (of 1 KiB) and of
// inodes.
func setQuotaLimits(t *testing.T, img string, id uint32, blockLimit, inodeLimit uint64) {
	t.Helper()

	quota := openQuotaFile(t, img)
	number := uint32(1)

	for shift := 24; shift >= 0; shift -= 8 {
		index := (id >> shift) & 0xff
		number = binary.LittleEndian.Uint32(quota.readBlock(t, number)[index*4:])

		if number == 0 {
			t.Fatalf("id %d isn't in the quota tree", id)
		}
	}

	block := quota.readBlock(t, number)

	for at := 16; at+72 <= quotaBlock; at += 72 {
		entry := block[at : at+72]

		if binary.LittleEndian.Uint32(entry) == id {
			binary.LittleEndian.PutUint64(entry[8:], inodeLimit)  // dqb_ihardlimit
			binary.LittleEndian.PutUint64(entry[32:], blockLimit) // dqb_bhardlimit
			writeAt(t, img, quota.getOffset(number), block)

			return
		}
	}

	t.Fatalf("id %d isn't in its quota block", id)
}

func TestQuotaLimits(t *testing.T) {
	walker := buildWalker(t)
	img := createImage(t, "64M", "-O", "quota")

	runEntries(t, walker, img, "mkdir d 755", "commit") // this creates the entry for uid 1000
	checkImage(t, img, "the first files")

	// 1 MiB and 6 inodes, of which the directory is one
	setQuotaLimits(t, img, 1000, 1024, 6)
	checkImage(t, img, "setting the limits")
	runEntries(t, walker, img,
		"create d/a 644",
		"write d/a 0 500000 1",
		"expect DQUOT",
		"write d/a 500000 1000000 2",
		"create d/b 644",
		"create d/c 644",
		"create d/e 644",
		"create d/f 644",
		"expect DQUOT",
		"create d/g 644",
		"expect DQUOT",
		"mkdir d/h 755",
		// freeing space makes it possible to write again
		"trunc d/a 0",
		"unlink d/b",
		"create d/g 644",
		"write d/g 0 900000 3",
		// there are no limits for root
		"chown d/g 0 0",
		"write d/g 900000 3000000 4",
	)

	checkImage(t, img, "reaching the limits")

	file := walkImage(t, walker, 0, img)["d/g"]

	if file == nil || file.Size != 3900000 {
		t.Fatalf("d/g: %+v", file)
	}
}

// TestQuotaGrowingTree allocates every other block of a file until the user's limit is reached. The
// limits are chosen so that it's reached at each step of making the extent tree larger, when some of
// its new blocks have been allocated already but there's none left for the others. e2fsck then has to
// agree with the number of blocks in the inode.
func TestQuotaGrowingTree(t *testing.T) {
	const pieces = 400

	walker := buildWalker(t)
	fresh := createImage(t, "64M", "-O", "quota", "-b", "1024")

	runEntries(t, walker, fresh, "mkdir d 755", "commit")

	contents, err := os.ReadFile(fresh)

	if err != nil {
		t.Fatal(err)
	}

	var entries []string

	entries = append(entries, "create d/a 644")

	for i := range pieces {
		entries = append(entries, fmt.Sprintf("try falloc d/a %d 1024 0", i*2048))
	}

	// a leaf has room for 84 extents, and the root for 4 leaves
	for _, limit := range []uint64{5, 6, 7, 8, 88, 89, 90, 91, 92, 170, 175, 338, 339, 340, 341, 342, 343, 344, 345, 346, 347} {
		img := filepath.Join(t.TempDir(), "fs.img")

		if err := os.WriteFile(img, contents, 0o644); err != nil {
			t.Fatal(err)
		}

		setQuotaLimits(t, img, 1000, limit, 100)
		runEntries(t, walker, img, entries...)
		checkImage(t, img, fmt.Sprintf("reaching a limit of %d KiB", limit))

		if err := os.Remove(img); err != nil {
			t.Fatal(err)
		}
	}
}

// TestQuotaLoops mounts a volume with a damaged quota file, where each block of the tree refers to the
// next one 256 times. Following all of these would take minutes. Instead the volume has to be mounted
// read-only right away, with its files still readable.
func TestQuotaLoops(t *testing.T) {
	const limit = 10 * time.Second

	walker := buildWalker(t)
	img := createImage(t, "64M", "-O", "quota")

	runEntries(t, walker, img, "mkdir d 755", "create d/a 644", "write d/a 0 5000 1", "commit")

	quota := openQuotaFile(t, img)
	number := uint32(1)

	// the path to the entry for ID 0 begins with the first reference in each block
	for range 4 {
		block := quota.readBlock(t, number)
		next := binary.LittleEndian.Uint32(block)

		for at := 0; at < quotaBlock; at += 4 {
			binary.LittleEndian.PutUint32(block[at:], next)
		}

		writeAt(t, img, quota.getOffset(number), block)
		number = next
	}

	begin := time.Now()
	stdout, stderr, code := runWalker(walker, nil, "-v", "-w", img, "walk")
	took := time.Since(begin)

	// it exits with 1 because it has found the damage
	if code != 1 || !strings.Contains(stderr, "quota file is damaged") || !strings.Contains(stdout, "d/a") {
		t.Fatalf("exit code %d:\n%s\n%s", code, getTail(stderr), getTail(stdout))
	}

	if took > limit {
		t.Fatalf("mounting took %s", took)
	}
}

// TestQuotaFreeList damages the list of quota blocks with free entries, so that it refers to a block
// far behind the end of the file. The file mustn't grow up to there.
func TestQuotaFreeList(t *testing.T) {
	walker := buildWalker(t)
	img := createImage(t, "64M", "-O", "quota")

	runEntries(t, walker, img, "mkdir d 755", "commit")

	quota := openQuotaFile(t, img)
	header := quota.readBlock(t, 0)
	number := binary.LittleEndian.Uint32(header[8+20:]) // dqi_free_entry
	block := quota.readBlock(t, number)

	binary.LittleEndian.PutUint32(block, 0x3fffffff) // dqdh_next_free
	writeAt(t, img, quota.getOffset(number), block)

	entries := []string{"create d/a 644"}

	for id := range 20 { // more than fit into the block
		entries = append(entries, "chown d/a "+strconv.Itoa(2000+id)+" 0")
	}

	script := img + ".script"

	if err := os.WriteFile(script, []byte(strings.Join(entries, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, stderr, _ := runWalker(walker, nil, "-v", "-w", img, "run", script)

	if !strings.Contains(stderr, "quota free list reference") {
		t.Fatalf("the damage wasn't found:\n%s", getTail(stderr))
	}

	stat := runCommand(t, "debugfs", "-R", "stat <3>", img)
	size := regexp.MustCompile(`Size: (\d+)`).FindStringSubmatch(stat)

	if size == nil || len(size[1]) > 6 {
		t.Fatalf("the quota file has grown:\n%s", stat)
	}
}
