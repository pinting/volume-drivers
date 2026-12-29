package main

import (
	"path"
	"strings"
)

const (
	DefaultMinTokens      = 28
	MinAllowedTokens      = 8
	LargeFileBytes        = 150 * 1024
	ExhaustiveMaxRefFiles = 600
	MaxRefBatchFiles      = 500
	MaxRefBatchBytes      = 12 * 1024 * 1024
	DefaultMaxJobs        = 4
	MaxVerifyTokens       = 4096
	MaxMappingTokens      = 800
	MaxExcerptLines       = 12
	ScannerMaxLineSize    = 4 * 1024 * 1024
)

// ProjectConfig is a project's directory and license (as an SPDX identifier). Paths are relative to
// audit/.
type ProjectConfig struct {
	Name     string
	License  string
	Path     string
	IsTarget bool
	Optional bool
}

// PairException skips a directed pair (Target <- Ref), for cases where we know from the history
// that the shared code went in the opposite direction, which is compatible.
type PairException struct {
	Target string
	Ref    string
	Reason string
}

// ExceptionRule excludes third-party and public domain code from the scan.
type ExceptionRule struct {
	Name        string
	Description string
	Keywords    []string
}

// Matches returns whether a relative path (with slashes) is covered by this rule. A keyword matches
// either a whole part of the path (e.g. "lib/argon2/...") or any part of the filename (e.g.
// "common/sha256.c"), ignoring case.
func (r ExceptionRule) Matches(relPath string) bool {
	norm := strings.ToLower(strings.TrimPrefix(path.Clean(strings.ReplaceAll(relPath, "\\", "/")), "./"))
	segments := strings.Split(norm, "/")
	base := segments[len(segments)-1]

	for _, kw := range r.Keywords {
		needle := strings.ToLower(kw)
		if strings.Contains(base, needle) {
			return true
		}
		for _, seg := range segments {
			if seg == needle {
				return true
			}
		}
	}
	return false
}

// DefaultProjects contains the projects to scan and those to compare them with.
var DefaultProjects = []ProjectConfig{
	{
		Name:     "WinLUKS",
		License:  "LGPL-2.1-or-later",
		Path:     "../luks/src",
		IsTarget: true,
	},
	{
		Name:     "WinExt4",
		License:  "GPL-2.0-only",
		Path:     "../ext4/src",
		IsTarget: true,
	},
	{
		Name:     "WinBtrfs",
		License:  "LGPL-3.0-or-later",
		Path:     "../btrfs/src",
		IsTarget: false,
	},
	{
		Name:     "Linux",
		License:  "GPL-2.0-only",
		Path:     "3rd_party/linux",
		IsTarget: false,
	},
	{
		Name:     "cryptsetup",
		License:  "GPL-2.0-or-later",
		Path:     "3rd_party/cryptsetup",
		IsTarget: false,
	},
}

// DefaultPairExceptions contains the pairs that are skipped because of their git history.
var DefaultPairExceptions = []PairException{
	{
		Target: "WinLUKS",
		Ref:    "WinExt4",
		Reason: "provenance: shared driver plumbing was authored in WinLUKS (LGPL-2.1-or-later) first and copied into WinExt4 (GPL-2.0-or-later)",
	},
}

// DefaultExceptions excludes Argon2 (CC0-1.0 / Apache-2.0) and the public domain SHA-256.
var DefaultExceptions = []ExceptionRule{
	{
		Name:        "argon2",
		Description: "Vendored Argon2 reference implementation (CC0-1.0 / Apache-2.0)",
		Keywords:    []string{"argon2"},
	},
	{
		Name:        "sha256",
		Description: "Public-domain / Unlicense SHA-256 implementation",
		Keywords:    []string{"sha256"},
	},
}

// MatchException returns the first rule that matches relPath, if there is one.
func MatchException(relPath string, rules []ExceptionRule) (ExceptionRule, bool) {
	for _, rule := range rules {
		if rule.Matches(relPath) {
			return rule, true
		}
	}
	return ExceptionRule{}, false
}

// MatchPairException returns the first exception for this pair, if there is one.
func MatchPairException(target, ref string, rules []PairException) (PairException, bool) {
	for _, rule := range rules {
		if strings.EqualFold(rule.Target, target) && strings.EqualFold(rule.Ref, ref) {
			return rule, true
		}
	}
	return PairException{}, false
}
