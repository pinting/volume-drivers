// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"fmt"
	"regexp"
	"strconv"

	"volume-drivers.test/internal/common/hostexec"
)

// Part is a partition to put on a disk. Its contents are the first Size bytes of Source.
type Part struct {
	Source string
	Size   int64
	GPT    string // sgdisk's type code (8300, 0700, ...)
	MBR    byte   // MBR partition type
}

var firstSector = regexp.MustCompile(`First sector: (\d+)`)

// CreateGPTDisk creates a disk image with a GPT and copies the contents of the partitions into it.
// It uses sgdisk and 512-byte sectors, and returns the offsets of the partitions in bytes.
func CreateGPTDisk(path string, parts []Part, size int64) ([]int64, error) {
	if err := CreateSparse(path, size); err != nil {
		return nil, err
	}

	args := []string{"sgdisk", "-o"}

	for i, part := range parts {
		n := i + 1
		args = append(args,
			fmt.Sprintf("-n%d:0:+%dK", n, part.Size/1024),
			fmt.Sprintf("-t%d:%s", n, part.GPT),
			fmt.Sprintf("-c%d:part%d", n, n))
	}

	if _, err := hostexec.Must(nil, append(args, path)...); err != nil {
		return nil, err
	}

	var offsets []int64

	for i, part := range parts {
		offset, err := findGPTPartition(path, i+1)

		if err != nil {
			return nil, err
		}

		if part.Source != "" {
			if err := CopyRegion(part.Source, 0, path, offset, part.Size, false); err != nil {
				return nil, err
			}
		}

		offsets = append(offsets, offset)
	}

	return offsets, nil
}

// Placed is a partition with an exact place on the disk.
type Placed struct {
	Number int // entry in the partition table, starting from 1
	Start  int64
	Count  int64 // both in sectors of 512 bytes
	GPT    string
}

// CreatePlacedGPT creates a disk image with a GPT whose partitions are exactly where they're told
// to be, even if they aren't aligned.
func CreatePlacedGPT(path string, parts []Placed, size int64) error {
	if err := CreateSparse(path, size); err != nil {
		return err
	}

	args := []string{"sgdisk", "-o", "-a", "1"}

	for _, part := range parts {
		args = append(args,
			fmt.Sprintf("-n%d:%d:%d", part.Number, part.Start, part.Start+part.Count-1),
			fmt.Sprintf("-t%d:%s", part.Number, part.GPT))
	}

	_, err := hostexec.Must(nil, append(args, path)...)

	return err
}

func findGPTPartition(path string, n int) (int64, error) {
	r, err := hostexec.Must(nil, "sgdisk", "-i", strconv.Itoa(n), path)

	if err != nil {
		return 0, err
	}

	found := firstSector.FindStringSubmatch(string(r.Stdout))

	if found == nil {
		return 0, fmt.Errorf("sgdisk -i %d: no first sector", n)
	}

	lba, err := strconv.ParseInt(found[1], 10, 64)

	return lba * 512, err
}
