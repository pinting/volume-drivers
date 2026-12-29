// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"

	"volume-drivers.test/internal/common/image"
)

// Node is a file, directory etc. in a subvolume. It's either read from the disk using Linux's
// tools, or created by a send stream.
type Node struct {
	Type    byte // 'f', 'd', 'l' (symlink), 'c', 'b', 'p' (FIFO), 's' (socket)
	Mode    uint32
	UID     uint64
	GID     uint64
	Major   uint64
	Minor   uint64
	Mtime   string // seconds.nanoseconds; for a stream this is "" until it's sent after the last change
	Size    int64
	Hash    string // hash of the file's contents
	Target  string
	Xattrs  map[string]string
	Entries map[string]*Node

	data []byte
}

// maxFile is the maximum size of a file, as we keep the contents in memory.
const maxFile = 1 << 30

func (n *Node) contains(other *Node) bool {
	if n == other {
		return true
	}

	for _, entry := range n.Entries {
		if entry.contains(other) {
			return true
		}
	}

	return false
}

// resize truncates a file, or extends it with zeroes.
func (n *Node) resize(size uint64) error {
	if size > maxFile {
		return fmt.Errorf("to %d bytes", size)
	}

	if old := uint64(len(n.data)); size < old {
		n.data = n.data[:size:size]
	} else {
		n.data = append(n.data, make([]byte, size-old)...)
	}

	n.Mtime = ""

	return nil
}

// write writes data to a file.
func (n *Node) write(off uint64, data []byte) error {
	if off > maxFile {
		return fmt.Errorf("data at %d", off)
	}

	if err := n.resize(max(off+uint64(len(data)), uint64(len(n.data)))); err != nil {
		return err
	}

	copy(n.data[off:], data)

	return nil
}

// hash sets the size and hash of this file, or of all files below this directory.
func (n *Node) hash() {
	if n.Type == 'f' {
		n.Size = int64(len(n.data))
		n.Hash = image.HashBytes(n.data)
	}

	for _, entry := range n.Entries {
		entry.hash()
	}
}
