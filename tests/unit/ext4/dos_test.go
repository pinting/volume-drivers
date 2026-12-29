// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"strings"
	"testing"
)

// TestDosAttributes checks that Windows' attributes are compatible with Linux. debugfs has to see
// what the core writes in Samba's format, and the core has to understand what others have written,
// or leave it alone.
func TestDosAttributes(t *testing.T) {
	walker := buildWalker(t)

	for name, options := range map[string][]string{
		"256 byte inodes": {"-I", "256"},
		"128 byte inodes": {"-I", "128"}, // the attribute is stored in a separate block
	} {
		t.Run(name, func(t *testing.T) {
			img := createImage(t, "16M", options...)

			runEntries(t, walker, img,
				"create f 644", "isdos f none", "dos f 0x22", "isdos f 0x22", "mkdir d 755", "dos d 0x10000007", "create zero 644",
				"dos zero 0", "isdos zero 0", "create gone 644", "dos gone 6", "dos gone none", "dos gone none",
				"setxattr f user.other 40 1", "isdos f 0x22",
				// Linux doesn't allow user xattrs for symlinks
				"symlink l f", "isdos l none", "dos l 0x12", "isdos l 0x12",
				"symlink long "+strings.Repeat("a/", 100)+"f", "dos long 0x10", "isdos long 0x10")

			for path, want := range map[string]string{"/f": `"0x22"`, "/d": `"0x10000007"`, "/zero": `"0x0"`} {
				if out := runCommand(t, "debugfs", "-R", "ea_get "+path+" user.DOSATTRIB", img); !strings.Contains(out, want) {
					t.Errorf("%s: debugfs reads %q, want %s", path, out, want)
				}
			}

			if out := runCommand(t, "debugfs", "-R", "ea_get /l trusted.DOSATTRIB", img); !strings.Contains(out, `"0x12"`) {
				t.Errorf("the link: debugfs reads %q", out)
			}

			if out := runCommand(t, "debugfs", "-R", "ea_list /gone", img); strings.Contains(out, "DOSATTRIB") {
				t.Errorf("attributes that were taken away are still there: %s", out)
			}

			checkImage(t, img, "after setting attributes")

			for value, want := range map[string]string{
				"0x6": "6", "0X1F": "0x1f", "0x": "none", "22": "none", "0x123456789": "none", "0x2g": "none", "x": "none",
				"0xffffffff": "0x7fffffff",
			} {
				runCommand(t, "debugfs", "-w", "-R", "ea_set /f user.DOSATTRIB "+value, img)
				runEntries(t, walker, img, "isdos f "+want)
			}

			runEntries(t, walker, img, "isdos d 0x10000007", "dos f 0x20", "isdos f 0x20")
			checkImage(t, img, "at the end")
		})
	}
}
