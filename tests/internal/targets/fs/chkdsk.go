// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"regexp"
	"slices"
	"strings"
)

// chkdskCommon matches the lines printed by a read-only chkdsk for a healthy volume, for any
// filesystem.
var chkdskCommon = []*regexp.Regexp{
	regexp.MustCompile(`^The type of the file system is \w+\.$`),
	regexp.MustCompile(`^Volume label is `),
	regexp.MustCompile(`^WARNING!  /F parameter not specified\.$`),
	regexp.MustCompile(`^Running CHKDSK in read-only mode\.$`),
	regexp.MustCompile(`^Total duration: `),
	regexp.MustCompile(`^CHKDSK_RC=3$`),
}

// IsNormalChkdskLine returns whether a line is matched by either chkdskCommon or extra.
func IsNormalChkdskLine(line string, extra []*regexp.Regexp) bool {
	line = strings.TrimSpace(line)

	return slices.ContainsFunc(slices.Concat(chkdskCommon, extra), func(normal *regexp.Regexp) bool {
		return normal.MatchString(line)
	})
}
