// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"os"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/harness"
)

const (
	quotaBlockSize = 1024
	quotaDepth     = 4 // of the tree of a user's quota
	quotaEntrySize = 72
)

// quotaFile is the quota file of a file system in an image: the kernel's format (vfsv1), for which debugfs has no
// command to set a limit.
type quotaFile struct {
	c      *harness.Ctx
	image  *os.File
	blocks []int64 // of the file system, where the quota file is
}

// limitQuota sets a user's hard limits. The user must have files already.
func limitQuota(c *harness.Ctx, img string, user uint32, kib, inodes uint64) {
	const userQuotaInode = "<3>"

	file, err := os.OpenFile(img, os.O_RDWR, 0)

	c.Must(err, "opening %s for quota edit", img)

	defer file.Close()

	q := &quotaFile{c: c, image: file}

	result, err := hostexec.Must(nil, "debugfs", "-R", "blocks "+userQuotaInode, img)

	c.Must(err, "debugfs blocks <3>")

	for _, field := range strings.Fields(string(result.Stdout)) {
		block, err := strconv.ParseInt(field, 10, 64)

		c.Must(err, "debugfs blocks <3>")

		q.blocks = append(q.blocks, block)
	}

	number := q.findLeaf(user)
	leaf := q.read(number)

	for at := 16; at+quotaEntrySize <= quotaBlockSize; at += quotaEntrySize {
		entry := leaf[at:]

		if binary.LittleEndian.Uint32(entry) != user {
			continue
		}

		binary.LittleEndian.PutUint64(entry[8:], inodes)
		binary.LittleEndian.PutUint64(entry[32:], kib)

		_, err := file.WriteAt(leaf, q.locate(number))

		c.Must(err, "writing quota limits")

		return
	}

	c.Fatalf("uid %d not found in quota leaf", user)
}

// findLeaf goes down the tree to the block with the user's entry.
func (q *quotaFile) findLeaf(user uint32) uint32 {
	number := uint32(1)

	for depth := range quotaDepth {
		index := (user >> ((quotaDepth - 1 - depth) * 8)) & 0xff
		number = binary.LittleEndian.Uint32(q.read(number)[index*4:])

		q.c.Expect(number != 0, "uid %d missing from quota tree", user)
	}

	return number
}

func (q *quotaFile) read(number uint32) []byte {
	block := make([]byte, quotaBlockSize)
	_, err := q.image.ReadAt(block, q.locate(number))

	q.c.Must(err, "reading a block of the quota file")

	return block
}

// locate returns where a block of the quota file is in the image.
func (q *quotaFile) locate(number uint32) int64 {
	const blockSize = 4096

	position := int64(number) * quotaBlockSize

	return q.blocks[position/blockSize]*blockSize + position%blockSize
}
