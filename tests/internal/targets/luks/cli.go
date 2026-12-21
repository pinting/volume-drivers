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
