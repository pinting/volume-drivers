// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"encoding/binary"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"volume-drivers.test/internal/common/image"
)

// Quota limits: e2fsprogs can't set limits, so the test writes them into the user quota
// file's entry itself (the v2r1 tree: 1 KiB blocks, four levels on the id's bytes, then
// 72-byte entries after a 16-byte data block header), and the core must refuse what
// would pass them, keeping usage right (e2fsck checks it).

const quotaBlock = 1024

// quotaFile is the user quota file of an image.
type quotaFile struct {
	img       string
	blocks    []int64 // of the file, in order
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

// getOffset returns where in the image a quota block is.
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

// setQuotaLimits sets the hard limits of a user id, of blocks (1 KiB units) and inodes.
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

	runEntries(t, walker, img, "mkdir d 755", "commit") // uid 1000 gets its entry
	checkImage(t, img, "the first files")

	// 1 MiB, 6 inodes: the directory is one of them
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
		// freeing makes room again
		"trunc d/a 0",
		"unlink d/b",
		"create d/g 644",
		"write d/g 0 900000 3",
		// root isn't limited
		"chown d/g 0 0",
		"write d/g 900000 3000000 4",
	)

	checkImage(t, img, "reaching the limits")

	file := walkImage(t, walker, 0, img)["d/g"]

	if file == nil || file.Size != 3900000 {
		t.Fatalf("d/g: %+v", file)
	}
}
