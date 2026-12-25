// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Command srcpatch adapts third-party test sources that tests/thirdparty/fetch-fstests.sh
// downloads, so they build with MinGW-w64 and run on Python 3:
//
//	srcpatch winfstest DIR WINERROR_H   winfstest (secfs.tar.gz's winfstest/): MSVC-only
//	                                    constructs, error names MinGW lacks, Python 2 -> 3
//	srcpatch fsx FSX_C                  WinFsp's fsx: MinGW-w64's signal type and errno mapping
package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	var err error

	switch {
	case len(os.Args) == 4 && os.Args[1] == "winfstest":
		err = patchWinfstest(os.Args[2], os.Args[3])
	case len(os.Args) == 3 && os.Args[1] == "fsx":
		err = editFile(os.Args[2], patchFsx)
	default:
		fmt.Fprintln(os.Stderr, "usage: srcpatch winfstest DIR WINERROR_H | fsx FSX_C")
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "srcpatch:", err)
		os.Exit(1)
	}
}

func editFile(path string, edit func(string) (string, error)) error {
	text, err := os.ReadFile(path)

	if err != nil {
		return err
	}

	edited, err := edit(string(text))

	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	return os.WriteFile(path, []byte(edited), 0o644)
}

// replaceOnce replaces old, which must occur exactly once (else upstream changed).
func replaceOnce(text, old, new string) (string, error) {
	if n := strings.Count(text, old); n != 1 {
		return text, fmt.Errorf("%q occurs %d times, expected once", old, n)
	}

	return strings.Replace(text, old, new, 1), nil
}
