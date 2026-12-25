// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F42",
		Name: "replace-by-rename",
		Run:  testReplaceByRename,
		SkipOn: func(fileSystem string, _ bool) string {
			if fileSystem == "exfat" {
				return "exFAT has neither POSIX semantics nor hard links"
			}

			return ""
		},
		Title: "renames and hard links over files, and over folders that are empty, full, in use or read-only, with and without " +
			"POSIX semantics: what is replaced, and what Windows is told where it isn't",
	})
}

//go:embed replace.ps1
var replaceScript string

const (
	denied   = "c0000022"
	sharing  = "c0000043"
	aFolder  = "c00000ba"
	notEmpty = "c0000101"
	noFolder = "c0000103"
)

// predictReplace is the status with which a file or folder takes the place of another.
func predictReplace(fileSystem string, posix, folder bool, over string) string {
	const replaced = "0"
	ext4 := fileSystem == "ext4"

	switch {
	case !folder && over == "file":
		return replaced
	case !posix && over == "file" && !ext4: // (ext4's core, like Linux, knows no such replacement)
		return replaced
	case !posix:
		return denied
	case !folder:
		return aFolder
	case over == "file":
		return noFolder
	case over == "full":
		return notEmpty
	case over == "open":
		return sharing
	case over == "readonly" && !ext4: // (where folders have no such attribute)
		return denied
	}

	return replaced
}

// testReplaceByRename: the expected results are NTFS'.
func testReplaceByRename(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f42", Size: 128 * MiB, NVMe: true})
	want := map[string]string{}

	for _, flags := range []string{"plain", "posix"} {
		for _, how := range []string{"file", "link", "folder"} {
			for _, over := range []string{"file", "empty", "full", "open", "openshared", "readonly", "stream"} {
				want[flags+" "+how+" over "+over] = predictReplace(c.FS.Name(), flags == "posix", how == "folder", over)
			}
		}
	}

	out := c.MustRunPS(fmt.Sprintf("$root = '%s'\n", v.Path(""))+replaceScript, 5*time.Minute)
	got := map[string]string{}

	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if name, r, ok := strings.Cut(l, ": "); ok {
			got[name] = r
		}
	}

	var wrong []string

	for name, w := range want {
		after := " replaced"

		if w != "0" {
			after = " kept"
		}

		if got[name] != w+after {
			wrong = append(wrong, fmt.Sprintf("%s: %q, expected %q", name, got[name], w+after))
		}
	}

	slices.Sort(wrong)
	c.Expect(len(wrong) == 0,
		"F42: %d of %d are wrong:\n%s", len(wrong), len(want), report.Head(strings.Join(wrong, "\n"), 3000))

	v.Finish()
}
