// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package image has functions for disk images on the host, i.e. sparse files, reading and writing
// regions, hashes and partition tables.
package image

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"syscall"
)

// Units for sizes.
const (
	KiB int64 = 1 << 10
	MiB int64 = 1 << 20
	GiB int64 = 1 << 30
	TiB int64 = 1 << 40
)

// CreateSparse creates or replaces a sparse file of size bytes.
func CreateSparse(path string, size int64) error {
	_ = os.Remove(path)
	file, err := os.Create(path)

	if err != nil {
		return err
	}

	return errors.Join(file.Truncate(size), file.Close())
}

// Preallocate allocates all blocks of an existing file, with holes staying zeroes, so that writing
// to it doesn't have to. On a tmpfs the host allocates a page for every 4 KiB written to a hole. In
// a benchmark this would count against whichever volume writes to a hole first.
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

// checkSpace returns an error if there isn't enough space on the filesystem to fill the file's
// holes. If it became full, writes to all other disks on it would fail in the middle of a test.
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

// PreallocReserve is the amount that Preallocate leaves free on the filesystem.
var PreallocReserve = 2 * GiB

// IsZero returns whether data consists only of zeroes.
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

// WriteAt writes data at off to an existing file.
func WriteAt(path string, off int64, data []byte) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer f.Close()

	_, err = f.WriteAt(data, off)

	return err
}

// CountZeroBlocks returns the number of zeroed 4 KiB blocks from off to the end. Discarded ranges
// of a disk image are read as zeroes.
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
