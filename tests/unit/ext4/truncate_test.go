// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"path/filepath"
	"regexp"
	"testing"
)

// TestTruncateToSameSize: blocks that were allocated past a file's end (for data that's still in the cache, say) go
// when the file is cut to the size that it has, as on Linux.
func TestTruncateToSameSize(t *testing.T) {
	walker := e4walk(t)
	img := filepath.Join(t.TempDir(), "fs.img")
	run(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-I", "256", "-O", "^inline_data", img, "32M")
	runScript(t, walker, img, "create empty 644\nfalloc empty 0 3000000 1\n"+
		"create short 644\nwrite short 0 5000 7\nfalloc short 0 3000000 1\n"+
		"create kept 644\nfalloc kept 0 1048576 1\ncommit\n"+
		"trunc empty 0\ntrunc short 5000\n")
	fsck(t, img, "after cutting files to their size")
	for _, f := range []struct{ name, size, sectors string }{{"empty", "0", "0"}, {"short", "5000", "16"}, {"kept", "0", "2048"}} {
		out := run(t, "debugfs", "-R", "stat /"+f.name, img)
		size, blocks := regexp.MustCompile(`Size: (\d+)`).FindStringSubmatch(out), regexp.MustCompile(`Blockcount: (\d+)`).FindStringSubmatch(out)
		if size == nil || blocks == nil || size[1] != f.size || blocks[1] != f.sectors {
			t.Errorf("%s: size and sectors %v %v, expected %s and %s", f.name, size, blocks, f.size, f.sectors)
		}
	}
}
