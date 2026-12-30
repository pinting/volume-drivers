// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"testing"
)

// TestNamesOfFiles finds all names of files that have hard links in lots of different directories.
func TestNamesOfFiles(t *testing.T) {
	walker := buildWalker(t)

	for name, options := range map[string][]string{
		"default":     {"-b", "4096"},
		"no filetype": {"-b", "1024", "-O", "^filetype"},
		"inline_data": {"-O", "inline_data"},
		"ext2":        {"-t", "ext2"},
	} {
		t.Run(name, func(t *testing.T) {
			img := createImage(t, "32M", options...)
			lines := []string{"create f 644", "create other 644", "mkdir d 755", "names f / 1", "names f d 1", "names d / 1"}
			dir := "d"

			// a deep tree with other directories next to it
			for i := range 40 {
				lines = append(lines, fmt.Sprintf("mkdir %s/beside%d 755", dir, i), fmt.Sprintf("link f %s/beside%d/name", dir, i),
					fmt.Sprintf("link f %s/second", dir))
				dir = fmt.Sprintf("%s/n%d", dir, i)
				lines = append(lines, "mkdir "+dir+" 755")
			}

			// a directory that has an index
			for i := range 600 {
				lines = append(lines, fmt.Sprintf("create %s/a_rather_long_name_of_a_file_%d 644", dir, i))
			}

			lines = append(lines, "link f "+dir+"/last", "names f / 82", "names f "+dir+" 82", "names f d 82", "names other d 1",
				"names "+dir+" / 1", "names "+dir+"/a_rather_long_name_of_a_file_300 d 1", "unlink f", "names "+dir+"/last / 81")

			runEntries(t, walker, img, lines...)
			checkImage(t, img, "after the search")
		})
	}
}

// TestNamesBelowLoop finds a file's names on a damaged volume, where the root contains itself. The search
// used to start again from the root forever.
func TestNamesBelowLoop(t *testing.T) {
	walker := buildWalker(t)
	img := createImage(t, "16M", "-b", "4096")

	runEntries(t, walker, img, "mkdir d 755", "mkdir d/e 755", "create d/e/f 644", "link d/e/f d/e/g")
	runCommand(t, "debugfs", "-w", "-R", "link <2> loop", img)
	runEntries(t, walker, img, "names d/e/f / 2")
}
