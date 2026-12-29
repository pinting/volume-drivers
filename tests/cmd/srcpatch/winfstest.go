// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	errorRef = regexp.MustCompile(`ERR\((\w+)\)`)
	define   = regexp.MustCompile(`#define\s+(\w+)`)
	wcstoull = regexp.MustCompile(`\bwcstoull\(`)
)

// python3 has the changes from Python 2 for the few constructs used by winfstest.
var python3 = []struct {
	old *regexp.Regexp
	new string
}{
	{old: regexp.MustCompile(`(?m)^(\s*)print >>sys\.stderr, (.*)$`), new: "${1}print(${2}, file=sys.stderr)"},
	{old: regexp.MustCompile(`(?m)^(\s*)print >>sys\.stderr$`), new: "${1}print(file=sys.stderr)"},
	{old: regexp.MustCompile(`(?m)^(\s*)print (.+)$`), new: "${1}print(${2})"},
	{old: regexp.MustCompile(`except (\w+(?:\.\w+)*), (\w+):`), new: "except ${1} as ${2}:"},
	{old: regexp.MustCompile(`\bxrange\(`), new: "range("},
}

func patchWinfstest(dir, winerror string) error {
	defined, err := readDefines(winerror)

	if err != nil {
		return err
	}

	if err := editFile(filepath.Join(dir, "winfstest.c"), patchSource); err != nil {
		return err
	}

	removeErrors := func(text string) (string, error) { return removeUnknownErrors(text, defined), nil }

	if err := editFile(filepath.Join(dir, "winerror.i"), removeErrors); err != nil {
		return err
	}

	if err := editFile(filepath.Join(dir, "winfstest.py"), patchHarness); err != nil {
		return err
	}

	return filepath.WalkDir(filepath.Join(dir, "t"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".t" {
			return err
		}

		return editFile(path, func(text string) (string, error) { return portToPython3(text), nil })
	})
}

func readDefines(header string) (map[string]bool, error) {
	text, err := os.ReadFile(header)

	if err != nil {
		return nil, err
	}

	defined := map[string]bool{}

	for _, found := range define.FindAllStringSubmatch(string(text), -1) {
		defined[found[1]] = true
	}

	return defined, nil
}

// patchSource replaces wcstoull and L#x, which is token pasting that only MSVC supports.
func patchSource(text string) (string, error) {
	text = strings.ReplaceAll(text, "{ L#n,", "{ WL_WIDEN(#n),")
	text = wcstoull.ReplaceAllString(text, "_wcstoui64(")

	return replaceOnce(text, "#define SYM(n)", "#define WL_WIDEN2(x) L##x\n#define WL_WIDEN(x) WL_WIDEN2(x)\n#define SYM(n)")
}

// removeUnknownErrors removes the error names that aren't defined in MinGW-w64's winerror.h.
func removeUnknownErrors(text string, defined map[string]bool) string {
	var kept strings.Builder

	for line := range strings.Lines(text) {
		if found := errorRef.FindStringSubmatch(line); found == nil || defined[found[1]] {
			kept.WriteString(line)
		}
	}

	return kept.String()
}

func patchHarness(text string) (string, error) {
	return replaceOnce(portToPython3(text), "stdin=subprocess.PIPE, stdout=subprocess.PIPE)",
		"stdin=subprocess.PIPE, stdout=subprocess.PIPE, universal_newlines=True)")
}

func portToPython3(text string) string {
	for _, change := range python3 {
		text = change.old.ReplaceAllString(text, change.new)
	}

	return text
}
