// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"hash/crc32"

	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

const (
	superblockAt = 64 << 10 // the first one; the second one is at 64 MiB
	superblock2  = 64 * mib
	nodeSize     = 16384
	headerSize   = 101 // struct btrfs_header
	itemSize     = 25  // struct btrfs_item
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func computeCRC(p []byte) uint32 {
	return crc32.Checksum(p, castagnoli)
}

// signBlock gives a block of metadata, or a superblock, the right checksum.
func signBlock(block []byte) {
	binary.LittleEndian.PutUint32(block, computeCRC(block[32:]))
}

// readChunks reads the chunks of a file system, whose devices are images, in the order of their addresses.
func readChunks(c *harness.Ctx, devices ...string) []btrfsfs.Chunk {
	chunks, err := btrfsfs.ReadChunks(devices...)

	c.Must(err, "reading the chunk tree")
	c.Expect(len(chunks) >= 3, "the chunk tree has only %d chunks", len(chunks))

	return chunks
}
