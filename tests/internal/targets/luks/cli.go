// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"regexp"
	"strconv"
)

var (
	openedVolume = regexp.MustCompile(`\(volume (\d+)`)
	trims        = regexp.MustCompile(`(\d+) trims`)
)

// ParseVolumeNumber returns the volume number from the output of "winluks open".
func ParseVolumeNumber(openOutput string) (int, bool) {
	found := openedVolume.FindStringSubmatch(openOutput)

	if found == nil {
		return 0, false
	}

	number, err := strconv.Atoi(found[1])

	return number, err == nil
}

// ParseTrimCount returns the number of TRIM requests that the volume has passed to the disk from
// the output of "winluks status", or 0 if it's not there.
func ParseTrimCount(status string) int {
	found := trims.FindStringSubmatch(status)

	if found == nil {
		return 0
	}

	count, _ := strconv.Atoi(found[1])

	return count
}
