// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"os"

	"volume-drivers.test/internal/common/image"
)

// conversion encrypts or decrypts the parts of a payload that contain data.
type conversion struct {
	crypter *Crypter
	encrypt bool // if this is false, chunks of zeroes are left out
	src     string
	srcBase int64 // offset of the payload in src
	dst     string
	dstBase int64
	size    int64 // size of the payload
	move    bool  // free the data in src after it has been converted

	in  *os.File
	out *os.File
}

func (v *conversion) run() error {
	mode := os.O_RDONLY

	if v.move {
		mode = os.O_RDWR
	}

	in, err := os.OpenFile(v.src, mode, 0)

	if err != nil {
		return err
	}

	defer in.Close()

	out, err := os.OpenFile(v.dst, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer out.Close()

	v.in = in
	v.out = out
	buffer := make([]byte, 4<<20)

	return v.visitChunks(func(off, length int64) error {
		for end := off + length; off < end; off += int64(len(buffer)) {
			if err := v.convert(off, buffer[:min(int64(len(buffer)), end-off)]); err != nil {
				return err
			}
		}

		return nil
	})
}

// visitChunks calls visit for the parts of the payload that contain data, rounded to whole chunks.
// The offsets are from the start of the payload.
func (v *conversion) visitChunks(visit func(off, n int64) error) error {
	next := int64(0) // two parts can be in the same chunk, which must only be converted once

	return image.VisitData(v.src, v.srcBase, v.size, func(off, n int64) error {
		start := max(next, (off-v.srcBase)&^(cryptChunk-1))
		end := min(v.size, (off-v.srcBase+n+cryptChunk-1)&^(cryptChunk-1))

		if start >= end {
			return nil
		}

		next = end

		return visit(start, end-start)
	})
}

// convert converts a part of the payload with the length of buffer.
func (v *conversion) convert(off int64, buffer []byte) error {
	if n, err := v.in.ReadAt(buffer, v.srcBase+off); n < len(buffer) {
		return fmt.Errorf("%s is shorter than the container (at %d): %v", v.src, v.srcBase+off+int64(n), err)
	}

	for i := 0; i < len(buffer); i += cryptChunk {
		chunk := buffer[i:min(len(buffer), i+cryptChunk)]

		if !v.encrypt && image.IsZero(chunk) {
			continue
		}

		converted, err := v.crypter.Crypt(off+int64(i), chunk, v.encrypt)

		if err != nil {
			return err
		}

		if _, err := v.out.WriteAt(converted, v.dstBase+off+int64(i)); err != nil {
			return err
		}
	}

	if !v.move {
		return nil
	}

	return image.PunchHole(v.in, v.srcBase+off, int64(len(buffer)))
}
