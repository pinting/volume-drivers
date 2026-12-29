// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"encoding/json"
	"fmt"
	"strconv"

	"volume-drivers.test/internal/common/hostexec"
)

// segment describes where the payload of a container is, and how it's encrypted.
type segment struct {
	offset  int64
	sector  int
	ivTweak int64
}

// readSegment gets the first segment from cryptsetup.
func readSegment(path string) (segment, error) {
	r, err := hostexec.Must(nil, "cryptsetup", "luksDump", "--dump-json-metadata", path)

	if err != nil {
		return segment{}, err
	}

	var metadata struct {
		Segments map[string]struct {
			Offset     string `json:"offset"`
			SectorSize int    `json:"sector_size"`
			IVTweak    string `json:"iv_tweak"`
		} `json:"segments"`
	}

	if err := json.Unmarshal(r.Stdout, &metadata); err != nil {
		return segment{}, fmt.Errorf("luksDump JSON: %w", err)
	}

	first, ok := metadata.Segments["0"]

	if !ok {
		return segment{}, fmt.Errorf("%s: no segment 0", path)
	}

	offset, _ := strconv.ParseInt(first.Offset, 10, 64)
	tweak, _ := strconv.ParseInt(first.IVTweak, 10, 64)

	return segment{offset: offset, sector: first.SectorSize, ivTweak: tweak}, nil
}
