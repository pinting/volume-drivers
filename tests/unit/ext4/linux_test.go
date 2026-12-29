// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// checkLinux extracts a directory using debugfs, i.e. Linux's code, and compares it with the model.
func checkLinux(t *testing.T, img, folder string, m *model) {
	t.Helper()

	var found problems

	dir := t.TempDir()

	exec.Command("debugfs", "-R", fmt.Sprintf("rdump %q %s", "/"+folder, dir), img).CombinedOutput()
	makeReadable(dir)

	_, start, _ := m.lookup(folder)

	compareExtracted(&found, start, filepath.Join(dir, folder))
	found.report(t)
}

// makeReadable sets normal permissions for a tree, as rdump copies those in the image.
func makeReadable(root string) {
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}

		if info.IsDir() {
			return os.Chmod(path, 0o755)
		}

		return os.Chmod(path, 0o644)
	})
}

// compareExtracted compares a directory in the model with one on the host, including everything
// below it.
func compareExtracted(found *problems, folder *node, dir string) {
	for name, child := range folder.children {
		path := filepath.Join(dir, name)

		switch {
		case child.foreign:
		case child.typ == 'f':
			content, err := os.ReadFile(path)

			if err != nil || !bytes.Equal(content, child.data) {
				found.add("debugfs: %s: %d bytes %s, want %d %s (%v)",
					path, len(content), crcOf(content), len(child.data), crcOf(child.data), err)
			}
		case child.typ == 'l':
			target, err := os.Readlink(path)

			if err != nil || target != child.target {
				found.add("debugfs: %s: link %q, want %q (%v)", path, target, child.target, err)
			}
		case child.typ == 'd':
			compareExtracted(found, child, path)
		}
	}
}
