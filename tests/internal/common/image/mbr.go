// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
)

const (
	mbrExtended    = 0x05
	mbrExtendedLBA = 0x0F
)

// CreateMBRDisk creates a disk image with an MBR. The partitions start at 1 MiB and are aligned to
// 1 MiB, and the LBAs are in units of sector bytes. It returns the offsets of the partitions in
// bytes.
func CreateMBRDisk(path string, parts []Part, size int64, sector int) ([]int64, error) {
	if err := CreateSparse(path, size); err != nil {
		return nil, err
	}

	var offsets []int64

	mbr := createMBR()
	next := MiB

	for i, part := range parts {
		putEntry(mbr, i, part.MBR, next/int64(sector), part.Size/int64(sector))

		if err := CopyRegion(part.Source, 0, path, next, part.Size, false); err != nil {
			return nil, err
		}

		offsets = append(offsets, next)
		next += alignMiB(part.Size)
	}

	return offsets, WriteAt(path, 0, mbr)
}

// CreateLogicalDisk creates a disk image with an MBR, whose first primary entry is an extended
// partition containing logical ones. Each of these has its EBR 1 MiB before it. It returns the
// offsets of the partitions in bytes. Windows numbers these from 1.
func CreateLogicalDisk(path string, parts []Part, size int64, sector int) ([]int64, error) {
	if err := CreateSparse(path, size); err != nil {
		return nil, err
	}

	var offsets []int64

	extended := MiB
	end := extended

	for _, part := range parts {
		offset := end + MiB
		offsets = append(offsets, offset)

		if err := CopyRegion(part.Source, 0, path, offset, part.Size, false); err != nil {
			return nil, err
		}

		end = offset + alignMiB(part.Size)
	}

	for i := range parts {
		if err := writeEBR(path, parts, offsets, i, extended, int64(sector)); err != nil {
			return nil, err
		}
	}

	mbr := createMBR()

	putEntry(mbr, 0, mbrExtendedLBA, extended/int64(sector), (end-extended)/int64(sector))

	return offsets, WriteAt(path, 0, mbr)
}

// FindMBRPartition returns the offset and length in bytes of an MBR partition, with n starting from
// 1.
func FindMBRPartition(path string, n, sector int) (int64, int64, error) {
	mbr, err := ReadAt(path, 0, 512)

	if err != nil {
		return 0, 0, err
	}

	if mbr[510] != 0x55 || mbr[511] != 0xaa {
		return 0, 0, fmt.Errorf("%s: no MBR", path)
	}

	entry := mbr[446+16*(n-1):]
	lba, count := binary.LittleEndian.Uint32(entry[8:]), binary.LittleEndian.Uint32(entry[12:])

	if entry[4] == 0 || count == 0 {
		return 0, 0, fmt.Errorf("%s: partition %d is empty", path, n)
	}

	return int64(lba) * int64(sector), int64(count) * int64(sector), nil
}

// writeEBR writes the table before logical partition i. It has two entries: the partition itself,
// relative to the table, and the table of the next one, relative to the extended partition.
func writeEBR(path string, parts []Part, offsets []int64, i int, extended, sector int64) error {
	table := createTable()
	at := offsets[i] - MiB

	putEntry(table, 0, parts[i].MBR, MiB/sector, parts[i].Size/sector)

	if i+1 < len(parts) {
		next := offsets[i+1] - MiB

		putEntry(table, 1, mbrExtended, (next-extended)/sector, (MiB+alignMiB(parts[i+1].Size))/sector)
	}

	return WriteAt(path, at, table)
}

func createMBR() []byte {
	mbr := createTable()
	_, _ = rand.Read(mbr[440:444]) // disk signature

	return mbr
}

// createTable returns an MBR or EBR without any partitions.
func createTable() []byte {
	table := make([]byte, 512)
	table[510], table[511] = 0x55, 0xaa

	return table
}

// putEntry sets entry i of a partition table to count sectors starting at lba.
func putEntry(table []byte, i int, typ byte, lba, count int64) {
	entry := table[446+16*i:]

	copy(entry[1:4], []byte{0xfe, 0xff, 0xff}) // there are no CHS addresses

	entry[4] = typ

	copy(entry[5:8], []byte{0xfe, 0xff, 0xff})
	binary.LittleEndian.PutUint32(entry[8:], uint32(lba))
	binary.LittleEndian.PutUint32(entry[12:], uint32(count))
}

func alignMiB(size int64) int64 {
	return (size + MiB - 1) / MiB * MiB
}
