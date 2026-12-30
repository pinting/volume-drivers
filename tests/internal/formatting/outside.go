// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package formatting

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

// block is the size of the pieces that are compared, so that a failure says where it was.
const block = 64 << 10

// outside contains the hashes of everything on a disk apart from one partition: the other
// partitions, the partition tables and the gaps.
type outside struct {
	path   string
	target region
	hashes [][sha256.Size]byte
}

func rememberOutside(c *harness.Ctx, path string, target region) *outside {
	o := &outside{path: path, target: target}
	o.hashes = o.read(c)

	return o
}

func (o *outside) read(c *harness.Ctx) [][sha256.Size]byte {
	file, err := os.Open(o.path)

	c.Must(err, "opening the disk")

	defer file.Close()

	info, err := file.Stat()

	c.Must(err, "size of the disk")

	var hashes [][sha256.Size]byte

	buf := make([]byte, block)

	for at := int64(0); at < info.Size(); at += block {
		piece := buf[:min(block, info.Size()-at)]
		_, err := file.ReadAt(piece, at)

		c.Must(err, "reading the disk at %d", at)

		// what belongs to the target may change
		from, to := max(o.target.offset, at), min(o.target.end(), at+int64(len(piece)))

		if from < to {
			clear(piece[from-at : to-at])
		}

		hashes = append(hashes, sha256.Sum256(piece))
	}

	return hashes
}

// check fails if anything outside of the target has changed.
func (o *outside) check(c *harness.Ctx, when string) {
	var changed []string

	for i, hash := range o.read(c) {
		if hash != o.hashes[i] {
			changed = append(changed, fmt.Sprint(int64(i)*block))
		}
	}

	c.Expect(len(changed) == 0, "%s: %d blocks outside of the partition (%d to %d) have changed, at %s",
		when, len(changed), o.target.offset, o.target.end(), strings.Join(changed[:min(len(changed), 20)], ", "))
}

// fillGaps writes data to all parts of a disk that are still empty. The first and last 32 KiB stay
// as they are, as a GPT has to have zeroes in its unused entries.
func fillGaps(c *harness.Ctx, path string, data []byte) {
	const (
		size = 4096
		ends = 32 << 10
	)

	disk, err := os.OpenFile(path, os.O_RDWR, 0)

	c.Must(err, "opening the disk")

	defer disk.Close()

	info, err := disk.Stat()

	c.Must(err, "size of the disk")

	buf := make([]byte, size)

	for at := int64(ends); at < info.Size()-ends; at += size {
		_, err := disk.ReadAt(buf, at)

		c.Must(err, "reading the disk")

		if image.IsZero(buf) {
			_, err = disk.WriteAt(data[at%int64(len(data)-size):][:size], at)

			c.Must(err, "filling a gap")
		}
	}
}
