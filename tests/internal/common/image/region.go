// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// Where Seek stops: at the next data, or at the next hole.
const (
	seekData = 3
	seekHole = 4
)

// CopyRegion copies length bytes from src at srcOff to dst at dstOff; create makes dst a
// new sparse file of dstOff+length bytes first.
func CopyRegion(src string, srcOff int64, dst string, dstOff, length int64, create bool) error {
	in, err := os.Open(src)

	if err != nil {
		return err
	}

	defer in.Close()

	return copyRegion(in, srcOff, dst, dstOff, length, create, false)
}

// MoveRegion is CopyRegion into a new file that frees what it has copied in src, so that the data
// isn't in memory twice (the images are in a tmpfs).
func MoveRegion(src string, srcOff int64, dst string, dstOff, length int64) error {
	in, err := os.OpenFile(src, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer in.Close()

	return copyRegion(in, srcOff, dst, dstOff, length, true, true)
}

// PunchHole frees the space of [off, off+n) of file, which reads as zeros then.
func PunchHole(file *os.File, off, n int64) error {
	const keepSize, punchHole = 1, 2

	if err := syscall.Fallocate(int(file.Fd()), keepSize|punchHole, off, n); err != nil {
		return fmt.Errorf("failed to free %d bytes at %d of %s: %w", n, off, file.Name(), err)
	}

	return nil
}

// VisitData calls visit(off, n) for each run of [off, off+length) of path that may hold data,
// in order, skipping holes (SEEK_DATA/SEEK_HOLE; where those aren't supported, all of it).
func VisitData(path string, off, length int64, visit func(off, n int64) error) error {
	file, err := os.Open(path)

	if err != nil {
		return err
	}

	defer file.Close()

	end := off + length

	for off < end {
		start, err := file.Seek(off, seekData)

		if errors.Is(err, syscall.ENXIO) {
			return nil // only holes from off on
		}

		if err != nil {
			return visit(off, end-off)
		}

		if start >= end {
			return nil
		}

		hole, err := file.Seek(start, seekHole)

		if err != nil || hole > end {
			hole = end
		}

		if err := visit(start, hole-start); err != nil {
			return err
		}

		off = hole
	}

	return nil
}

func copyRegion(in *os.File, srcOff int64, dst string, dstOff, length int64, create, free bool) error {
	if create {
		if err := CreateSparse(dst, dstOff+length); err != nil {
			return err
		}
	}

	out, err := os.OpenFile(dst, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer out.Close()

	buffer := make([]byte, 8*MiB)

	for done := int64(0); done < length; {
		chunk := buffer[:min(int64(len(buffer)), length-done)]
		n, err := in.ReadAt(chunk, srcOff+done)

		if n < len(chunk) {
			return fmt.Errorf("%s is shorter than expected (at %d): %v", in.Name(), srcOff+done+int64(n), err)
		}

		if err := writeChunk(out, chunk, dstOff+done, create); err != nil {
			return err
		}

		if free {
			if err := PunchHole(in, srcOff+done, int64(len(chunk))); err != nil {
				return err
			}
		}

		done += int64(len(chunk))
	}

	return nil
}

// writeChunk keeps holes: zeros are written only where the target holds data.
func writeChunk(out *os.File, chunk []byte, off int64, isNew bool) error {
	if IsZero(chunk) && (isNew || isHole(out, off, int64(len(chunk)))) {
		return nil
	}

	_, err := out.WriteAt(chunk, off)

	return err
}

// isHole reports whether [off, off+n) of file holds no data (SEEK_DATA finds none before its end).
func isHole(file *os.File, off, n int64) bool {
	next, err := file.Seek(off, seekData)

	if err != nil {
		return errors.Is(err, syscall.ENXIO) // no data after off
	}

	return next >= off+n
}
