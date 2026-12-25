// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"regexp"
	"strconv"
)

var volumeRE = regexp.MustCompile(`\(volume (\d+)`)

// VolumeNumber finds the number of the volume in what "winluks open" printed.
func VolumeNumber(openOutput string) (int, bool) {
	m := volumeRE.FindStringSubmatch(openOutput)

	if m == nil {
		return 0, false
	}

	n, err := strconv.Atoi(m[1])

	return n, err == nil
}

var trimsRE = regexp.MustCompile(`(\d+) trims`)

// TrimCount is how many TRIM requests the volume passed down, as "winluks status" shows it (0 if it doesn't).
func TrimCount(status string) int {
	n := 0

	if m := trimsRE.FindStringSubmatch(status); m != nil {
		n, _ = strconv.Atoi(m[1])
	}

	return n
}
