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

// ParseVolumeNumber finds the number of the volume in what "winluks open" printed.
func ParseVolumeNumber(openOutput string) (int, bool) {
	found := openedVolume.FindStringSubmatch(openOutput)

	if found == nil {
		return 0, false
	}

	number, err := strconv.Atoi(found[1])

	return number, err == nil
}

// ParseTrimCount returns how many TRIM requests the volume passed down, as "winluks status" shows it (0 if it doesn't).
func ParseTrimCount(status string) int {
	found := trims.FindStringSubmatch(status)

	if found == nil {
		return 0
	}

	count, _ := strconv.Atoi(found[1])

	return count
}
