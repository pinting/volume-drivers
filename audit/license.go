package main

import (
	"bufio"
	"os"
	"strings"
)

// LicenseKind is a type of license, sorted roughly from permissive to strong copyleft.
type LicenseKind int

const (
	LicUnknown LicenseKind = iota
	LicPermissive
	LicLGPL21Plus
	LicLGPL3Plus
	LicGPL2Plus
	LicGPL2Only
	LicGPL3Plus
	LicAGPL3
)

func (k LicenseKind) String() string {
	switch k {
	case LicPermissive:
		return "Permissive/PD"
	case LicLGPL21Plus:
		return "LGPL-2.1-or-later"
	case LicLGPL3Plus:
		return "LGPL-3.0-or-later"
	case LicGPL2Plus:
		return "GPL-2.0-or-later"
	case LicGPL2Only:
		return "GPL-2.0-only"
	case LicGPL3Plus:
		return "GPL-3.0"
	case LicAGPL3:
		return "AGPL-3.0"
	default:
		return "Unknown"
	}
}

// CompatKind is whether code with the reference's license can be used in the target project.
type CompatKind int

const (
	CompatOK CompatKind = iota
	CompatAttribution
	CompatUpgrade
	CompatConflict
	CompatUnknown
)

func (c CompatKind) String() string {
	switch c {
	case CompatOK:
		return "OK"
	case CompatAttribution:
		return "COMPATIBLE (check attribution)"
	case CompatUpgrade:
		return "LICENSE-UPGRADE-REQUIRED"
	case CompatConflict:
		return "CONFLICT"
	default:
		return "UNKNOWN"
	}
}

// NeedsAudit returns whether the license of ref is stronger than that of target or incompatible
// with it, which means that we need to check for copied code. It returns false if copying is
// allowed.
func (c CompatKind) NeedsAudit() bool {
	return c == CompatConflict || c == CompatUpgrade || c == CompatUnknown
}

func containsFold(hay, needle string) bool {
	return strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
}

func containsAnyFold(hay string, needles ...string) bool {
	lower := strings.ToLower(hay)
	for _, n := range needles {
		if strings.Contains(lower, strings.ToLower(n)) {
			return true
		}
	}
	return false
}

// ParseLicense returns the LicenseKind for an SPDX expression or the name of a license.
func ParseLicense(s string) LicenseKind {
	s = strings.TrimSpace(s)
	if s == "" {
		return LicUnknown
	}
	hasCopyleft := containsAnyFold(s, "AGPL", "LGPL", "GPL")
	hasAND := containsFold(s, " AND ")
	if containsAnyFold(s, "Unlicense", "CC0", "0BSD", "MIT", "BSD-", "Dual BSD/GPL", "Apache-2.0", "Public domain") {
		if !hasCopyleft || !hasAND {
			return LicPermissive
		}
	}
	if containsAnyFold(s, "AGPL-3", "AGPL3", "AGPLv3") {
		return LicAGPL3
	}
	if containsAnyFold(s, "LGPL-3", "LGPL3", "LGPLv3") {
		return LicLGPL3Plus
	}
	if containsAnyFold(s, "LGPL-2.1", "LGPL2.1", "LGPLv2.1") {
		return LicLGPL21Plus
	}
	if containsAnyFold(s, "GPL-3", "GPL3", "GPLv3") {
		return LicGPL3Plus
	}
	if containsAnyFold(s, "GPL-2.0-or-later", "GPL-2.0+") {
		return LicGPL2Plus
	}
	if containsAnyFold(s, "GPL-2.0-only", "GPL-2.0", "GPL2-only", "GPLv2") {
		return LicGPL2Only
	}
	return LicUnknown
}

// CheckCompat returns whether code with the license ref can be used in target.
func CheckCompat(target, ref LicenseKind) CompatKind {
	if target == LicUnknown || ref == LicUnknown {
		return CompatUnknown
	}
	if ref == LicPermissive || target == ref {
		return CompatAttribution
	}

	switch target {
	case LicGPL2Only:
		if ref == LicGPL2Plus || ref == LicLGPL21Plus {
			return CompatAttribution
		}
		return CompatConflict
	case LicGPL2Plus:
		switch ref {
		case LicLGPL21Plus:
			return CompatAttribution
		case LicLGPL3Plus, LicGPL3Plus:
			return CompatUpgrade
		default:
			return CompatConflict
		}
	case LicLGPL21Plus:
		if ref == LicLGPL3Plus {
			return CompatUpgrade
		}
		return CompatConflict
	case LicLGPL3Plus:
		if ref == LicLGPL21Plus {
			return CompatAttribution
		}
		return CompatConflict
	case LicGPL3Plus:
		if ref == LicLGPL21Plus || ref == LicLGPL3Plus || ref == LicGPL2Plus {
			return CompatAttribution
		}
		return CompatConflict
	case LicAGPL3:
		if ref == LicLGPL21Plus || ref == LicLGPL3Plus || ref == LicGPL2Plus || ref == LicGPL3Plus {
			return CompatAttribution
		}
		return CompatConflict
	case LicPermissive:
		return CompatConflict
	default:
		return CompatUnknown
	}
}

// EffectiveCompat does the same as CheckCompat using the licenses of the individual files, or those
// of the projects for files without one. The result is CompatConflict if the target project's
// license conflicts with that of the reference file.
func EffectiveCompat(projTarget, fileTarget, projRef, fileRef LicenseKind) (effTarget, effRef LicenseKind, compat CompatKind) {
	effTarget = projTarget
	if fileTarget != LicUnknown {
		effTarget = fileTarget
	}
	effRef = projRef
	if fileRef != LicUnknown {
		effRef = fileRef
	}

	compat = CheckCompat(effTarget, effRef)
	if compat != CompatConflict && effTarget != projTarget && effTarget != LicPermissive {
		if CheckCompat(projTarget, effRef) == CompatConflict {
			compat = CompatConflict
		}
	}
	return effTarget, effRef, compat
}

type headerHints struct {
	agpl, lgpl, gpl      bool
	v3, v21, v2, orLater bool
	permissive           bool
}

func (h *headerHints) observe(line string) {
	if containsAnyFold(line,
		"CC0 1.0",
		"Creative Commons CC0",
		"Public domain code",
		"release this file, and this file only, into the public domain",
		"into the public domain",
		"Unlicense",
		"Permission is hereby granted, free of charge",
		"Redistribution and use in source and binary forms",
	) {
		h.permissive = true
	}

	switch {
	case containsFold(line, "GNU Affero General Public License"):
		h.agpl = true
	case containsFold(line, "GNU Lesser General Public License"):
		h.lgpl = true
	case containsFold(line, "GNU General Public License"):
		h.gpl = true
	}

	if containsFold(line, "version 3") {
		h.v3 = true
	}
	if containsFold(line, "version 2.1") {
		h.v21 = true
	}
	if containsFold(line, "version 2") {
		h.v2 = true
	}
	if containsFold(line, "any later version") {
		h.orLater = true
	}
}

func (h headerHints) resolve() (LicenseKind, string) {
	if h.agpl || h.lgpl || h.gpl {
		switch {
		case h.agpl:
			return LicAGPL3, "AGPL-3.0 (header)"
		case h.lgpl && h.v3:
			return LicLGPL3Plus, "LGPL-3.0 (header)"
		case h.lgpl && h.v21:
			return LicLGPL21Plus, "LGPL-2.1 (header)"
		case h.gpl && h.v3:
			return LicGPL3Plus, "GPL-3.0 (header)"
		case h.gpl && h.v2:
			if h.orLater {
				return LicGPL2Plus, "GPL-2.0-or-later (header)"
			}
			return LicGPL2Only, "GPL-2.0-only (header)"
		}
	}
	if h.permissive {
		return LicPermissive, "Permissive/CC0/PD (header)"
	}
	return LicUnknown, ""
}

func extractSPDXTag(line string) (string, bool) {
	const prefix = "SPDX-License-Identifier:"
	idx := strings.Index(line, prefix)
	if idx < 0 {
		return "", false
	}
	rest := line[idx+len(prefix):]
	if end := strings.Index(rest, "*/"); end >= 0 {
		rest = rest[:end]
	}
	raw := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(rest), "*"))
	return raw, raw != ""
}

// ScanFileLicense looks for an SPDX-License-Identifier or a license notice in the first 35 lines.
func ScanFileLicense(path string) (LicenseKind, string) {
	f, err := os.Open(path)
	if err != nil {
		return LicUnknown, ""
	}
	defer f.Close()

	var hints headerHints
	sc := bufio.NewScanner(f)
	for ln := 0; ln < 35 && sc.Scan(); ln++ {
		line := sc.Text()
		if raw, ok := extractSPDXTag(line); ok {
			return ParseLicense(raw), raw
		}
		hints.observe(line)
	}
	return hints.resolve()
}
