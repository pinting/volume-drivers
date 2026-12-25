// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"fmt"
	"regexp"
	"strconv"

	"volume-drivers.test/internal/common/hostexec"
)

// Part is a partition to put on a disk: the content of Source (its first Size bytes).
type Part struct {
	Source string
	Size   int64
	GPT    string // sgdisk type code (8300, 0700, ...)
	MBR    byte   // MBR partition type
}

var firstSector = regexp.MustCompile(`First sector: (\d+)`)

// CreateGPTDisk makes a GPT disk image (sgdisk, 512-byte sectors) with the partitions' content
// copied in; returns the partitions' byte offsets.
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
