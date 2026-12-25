// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package image handles disk images on the host: sparse files, byte regions, hashes and
// partition tables.
package image

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// Size units.
const (
	KiB int64 = 1 << 10
	MiB int64 = 1 << 20
	GiB int64 = 1 << 30
	TiB int64 = 1 << 40
)

// Sparse creates (or replaces) a sparse file of size bytes.
func Sparse(path string, size int64) error {
	_ = os.Remove(path)
	f, err := os.Create(path)

	if err != nil {
		return err
	}

	if err := f.Truncate(size); err != nil {
		f.Close()

		return err
	}

	return f.Close()
}

// Preallocate gives every block of an existing file storage (the holes stay zeros), so that
// writes into it don't allocate: the host's tmpfs allocates a page per 4 KiB written into a
// hole, which benchmarks would otherwise count against whichever volume writes into holes.
func Preallocate(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer f.Close()

	st, err := f.Stat()

	if err != nil {
		return err
	}

	// (a full file system fails the writes of every other disk on it, in the middle of whatever a test is doing)
	var fs syscall.Statfs_t

	if sys, ok := st.Sys().(*syscall.Stat_t); ok && syscall.Fstatfs(int(f.Fd()), &fs) == nil {
		need := st.Size() - sys.Blocks*512

		if free := int64(fs.Bavail) * int64(fs.Bsize); free-need < PreallocReserve {
			return fmt.Errorf("%d MiB more for %s would leave %d MiB free, less than the %d MiB kept for other disks",
				need/MiB, path, (free-need)/MiB, PreallocReserve/MiB)
		}
	}

	return syscall.Fallocate(int(f.Fd()), 0, 0, st.Size())
}

// PreallocReserve is what Preallocate leaves free on the image's file system.
var PreallocReserve = 2 * GiB

// CopyRegion copies length bytes from src at srcOff to dst at dstOff; create makes dst a
// new sparse file of dstOff+length bytes first.
func CopyRegion(src string, srcOff int64, dst string, dstOff, length int64, create bool) error {
	return copyRegion(src, srcOff, dst, dstOff, length, create, func(off, n int64) error { return nil })
}

// MoveRegion is CopyRegion into a new file that frees what it has copied in src, so that the data
// isn't in memory twice (the images are in a tmpfs).
func MoveRegion(src string, srcOff int64, dst string, dstOff, length int64) error {
	f, err := os.OpenFile(src, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer f.Close()

	return copyRegion(src, srcOff, dst, dstOff, length, true, func(off, n int64) error { return PunchHole(f, off, n) })
}

// PunchHole frees the space of [off, off+n) of f, which reads as zeros then.
func PunchHole(f *os.File, off, n int64) error {
	const keepSize, punchHole = 1, 2

	if err := syscall.Fallocate(int(f.Fd()), keepSize|punchHole, off, n); err != nil {
		return fmt.Errorf("freeing %d bytes at %d of %s: %w", n, off, f.Name(), err)
	}

	return nil
}

func copyRegion(src string, srcOff int64, dst string, dstOff, length int64, create bool, copied func(off, n int64) error) error {
	if create {
		if err := Sparse(dst, dstOff+length); err != nil {
			return err
		}
	}

	in, err := os.Open(src)

	if err != nil {
		return err
	}

	defer in.Close()

	out, err := os.OpenFile(dst, os.O_RDWR, 0)

	if err != nil {
		return err
	}

	defer out.Close()

	buf := make([]byte, 8*MiB)

	for left := length; left > 0; {
		n := min(int64(len(buf)), left)
		k, err := in.ReadAt(buf[:n], srcOff)

		if int64(k) < n {
			return fmt.Errorf("%s is shorter than expected (at %d): %v", src, srcOff+int64(k), err)
		}

		if AllZero(buf[:n]) {
			// keep holes: a zero chunk is written only where the target holds data
			if !create && !isHole(out, dstOff, n) {
				if _, err := out.WriteAt(buf[:n], dstOff); err != nil {
					return err
				}
			}
		} else if _, err := out.WriteAt(buf[:n], dstOff); err != nil {
			return err
		}

		if err := copied(srcOff, n); err != nil {
			return err
		}

		srcOff += n
		dstOff += n
		left -= n
	}

	return nil
}

// isHole reports whether [off, off+n) of f holds no data (SEEK_DATA finds none before its end).
func isHole(f *os.File, off, n int64) bool {
	const seekData = 3
	next, err := f.Seek(off, seekData)

	if err != nil {
		return errors.Is(err, syscall.ENXIO) // no data after off
	}

	return next >= off+n
}

// DataRanges calls fn(off, n) for each run of [off, off+length) of path that may hold data,
// in order, skipping holes (SEEK_DATA/SEEK_HOLE; where those aren't supported, all of it).
func DataRanges(path string, off, length int64, fn func(off, n int64) error) error {
	const seekData, seekHole = 3, 4
	f, err := os.Open(path)

	if err != nil {
		return err
	}

	defer f.Close()

	end := off + length

	for off < end {
		d, err := f.Seek(off, seekData)

		if err != nil {
			if errors.Is(err, syscall.ENXIO) {
				return nil // only holes from off on
			}

			return fn(off, end-off)
		}

		if d >= end {
			return nil
		}

		h, err := f.Seek(d, seekHole)

		if err != nil || h > end {
			h = end
		}

		if err := fn(d, h-d); err != nil {
			return err
		}

		off = h
	}

	return nil
}

// AllZero reports whether b holds only zero bytes.
func AllZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}

	return true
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

// RegionSHA256 hashes length bytes at off (fewer if the file ends first).
func RegionSHA256(path string, off, length int64) (string, error) {
	f, err := os.Open(path)

	if err != nil {
		return "", err
	}

	defer f.Close()

	h := sha256.New()

	if _, err := io.Copy(h, io.NewSectionReader(f, off, length)); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileSHA256 hashes a whole file.
func FileSHA256(path string) (string, error) {
	st, err := os.Stat(path)

	if err != nil {
		return "", err
	}

	return RegionSHA256(path, 0, st.Size())
}

// BytesSHA256 hashes data (hex).
func BytesSHA256(b []byte) string {
	h := sha256.Sum256(b)

	return hex.EncodeToString(h[:])
}

// ZeroBlocks counts the all-zero 4 KiB blocks from off to the end (discarded ranges of a
// disk image read back as zeroes).
func ZeroBlocks(path string, off int64) (int, error) {
	f, err := os.Open(path)

	if err != nil {
		return 0, err
	}

	defer f.Close()

	buf := make([]byte, 4*MiB)
	z := 0

	for {
		n, err := f.ReadAt(buf, off)

		for i := 0; i+4096 <= n; i += 4096 {
			if AllZero(buf[i : i+4096]) {
				z++
			}
		}

		off += int64(n)

		if err == io.EOF || n == 0 {
			return z, nil
		}

		if err != nil {
			return z, err
		}
	}
}
