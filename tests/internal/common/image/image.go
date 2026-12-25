// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package image handles disk images on the host: sparse files, byte regions, hashes and
// partition tables.
package image

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"syscall"
)

// Size units.
const (
	KiB int64 = 1 << 10
	MiB int64 = 1 << 20
	GiB int64 = 1 << 30
	TiB int64 = 1 << 40
)

// CreateSparse creates (or replaces) a sparse file of size bytes.
func CreateSparse(path string, size int64) error {
	_ = os.Remove(path)
	file, err := os.Create(path)

	if err != nil {
		return err
	}

	return errors.Join(file.Truncate(size), file.Close())
}

// Preallocate gives every block of an existing file storage (the holes stay zeros), so that
// writes into it don't allocate: the host's tmpfs allocates a page per 4 KiB written into a
// hole, which benchmarks would otherwise count against whichever volume writes into holes.
func Preallocate(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer file.Close()

	info, err := file.Stat()

	if err != nil {
		return err
	}

	if err := checkSpace(file, info); err != nil {
		return err
	}

	return syscall.Fallocate(int(file.Fd()), 0, 0, info.Size())
}

// checkSpace returns an error if the file's holes don't fit on its file system. (A full one fails the writes of every
// other disk on it, in the middle of whatever a test is doing.)
func checkSpace(file *os.File, info os.FileInfo) error {
	var fs syscall.Statfs_t

	sys, ok := info.Sys().(*syscall.Stat_t)

	if !ok || syscall.Fstatfs(int(file.Fd()), &fs) != nil {
		return nil
	}

	need := info.Size() - sys.Blocks*512
	left := int64(fs.Bavail)*int64(fs.Bsize) - need

	if left < PreallocReserve {
		return fmt.Errorf("%d MiB more for %s would leave %d MiB free, less than the %d MiB kept for other disks",
			need/MiB, file.Name(), left/MiB, PreallocReserve/MiB)
	}

	return nil
}

// PreallocReserve is what Preallocate leaves free on the image's file system.
var PreallocReserve = 2 * GiB

// IsZero reports whether data holds only zero bytes.
func IsZero(data []byte) bool {
	return !slices.ContainsFunc(data, func(b byte) bool { return b != 0 })
}

// ReadAt reads length bytes at off.
func ReadAt(path string, off, length int64) ([]byte, error) {
	f, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	defer f.Close()

	b := make([]byte, length)

	if _, err := f.ReadAt(b, off); err != nil {
		return nil, fmt.Errorf("%s: reading %d bytes at %d: %w", path, length, off, err)
	}

	return b, nil
}

// WriteAt writes data at off of an existing file.
func WriteAt(path string, off int64, data []byte) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer f.Close()

	_, err = f.WriteAt(data, off)

	return err
}

// CountZeroBlocks counts the all-zero 4 KiB blocks from off to the end (discarded ranges of a
// disk image read back as zeroes).
func CountZeroBlocks(path string, off int64) (int, error) {
	file, err := os.Open(path)

	if err != nil {
		return 0, err
	}

	defer file.Close()

	buffer := make([]byte, 4*MiB)
	count := 0

	for {
		n, err := file.ReadAt(buffer, off)

		for i := 0; i+4096 <= n; i += 4096 {
			if IsZero(buffer[i : i+4096]) {
				count++
			}
		}

		off += int64(n)

		if errors.Is(err, io.EOF) {
			return count, nil
		}

		if err != nil {
			return count, err
		}
	}
}
