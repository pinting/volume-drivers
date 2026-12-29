// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"regexp"
	"strings"
)

// findField returns the first group of a pattern in some output, or "" if it doesn't match.
func findField(out, pattern string) string {
	found := regexp.MustCompile(pattern).FindStringSubmatch(out)

	if found == nil {
		return ""
	}

	return found[1]
}

func getLastLines(text string, count int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")

	return strings.TrimSpace(strings.Join(lines[max(0, len(lines)-count):], " "))
}

// joinLines converts a program's output to a single line.
func joinLines(text string) string {
	return strings.Join(strings.Fields(text), " ")
}
