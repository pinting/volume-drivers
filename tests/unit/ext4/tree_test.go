// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// maxProblems is the maximum number of differences to report for a comparison.
const maxProblems = 30

// problems collects errors, so that they can be reported in a fixed order.
type problems []string

func (p *problems) add(format string, args ...any) {
	*p = append(*p, fmt.Sprintf(format, args...))
}

func (p problems) report(t *testing.T) {
	t.Helper()
	sort.Strings(p)

	for _, problem := range p[:min(len(p), maxProblems)] {
		t.Error(problem)
	}

	if len(p) > maxProblems {
		t.Errorf("... %d more", len(p)-maxProblems)
	}
}

// readSourceTree returns the source tree as the core should see it.
func readSourceTree(t *testing.T, root string) ext4img.Tree {
	t.Helper()

	tree := ext4img.Tree{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || path == root {
			return err
		}

		name, _ := filepath.Rel(root, path)
		entry, err := readSourceEntry(path, info.Sys().(*syscall.Stat_t))
		tree[filepath.ToSlash(name)] = entry

		return err
	})

	if err != nil {
		t.Fatal(err)
	}

	return tree
}

func readSourceEntry(path string, stat *syscall.Stat_t) (*ext4img.Entry, error) {
	entry := &ext4img.Entry{
		Perm:    uint32(stat.Mode & 0o7777),
		UID:     stat.Uid,
		GID:     stat.Gid,
		Size:    stat.Size,
		Mtime:   stat.Mtim.Sec,
		Nsec:    -1,
		Ino:     stat.Ino,
		Content: "-",
		Xattrs:  "-",
	}

	var err error

	switch stat.Mode & syscall.S_IFMT {
	case syscall.S_IFREG:
		entry.Typ = 'f'
		entry.Content, err = ext4img.ComputeFileCRC(path)
	case syscall.S_IFDIR:
		entry.Typ = 'd'
		entry.Size = -1 // the sizes of directories are different
	case syscall.S_IFLNK:
		entry.Typ = 'l'
		entry.Content, err = os.Readlink(path)
		entry.Content = "->" + entry.Content
	case syscall.S_IFIFO:
		entry.Typ = 'p'
		entry.Size = 0
	}

	if entry.Typ != 'l' {
		entry.Xattrs = ext4img.ReadUserXattrs(path)
	}

	return entry, err
}

// compareSource compares what the core sees in an image with the source tree from which it was
// created.
func compareSource(t *testing.T, want, got ext4img.Tree) {
	t.Helper()

	var found problems

	for path, entry := range want {
		if got[path] == nil {
			found.add("missing: %s", path)
		} else {
			compareSourceEntry(&found, path, entry, got[path])
		}
	}

	for path := range got {
		if want[path] == nil {
			found.add("extra: %s", path)
		}
	}

	compareHardLinks(&found, want, got)
	found.report(t)
}

func compareSourceEntry(found *problems, path string, want, got *ext4img.Entry) {
	if want.Typ != got.Typ {
		found.add("%s: type %c, want %c", path, got.Typ, want.Typ)

		return
	}

	if want.Perm != got.Perm {
		found.add("%s: permissions %o, want %o", path, got.Perm, want.Perm)
	}

	if want.UID != got.UID || want.GID != got.GID {
		found.add("%s: owner %d:%d, want %d:%d", path, got.UID, got.GID, want.UID, want.GID)
	}

	if want.Size >= 0 && want.Size != got.Size {
		found.add("%s: size %d, want %d", path, got.Size, want.Size)
	}

	if want.Content != got.Content {
		found.add("%s: content %s, want %s", path, got.Content, want.Content)
	}

	if want.Xattrs != got.Xattrs {
		found.add("%s: xattrs %s, want %s", path, got.Xattrs, want.Xattrs)
	}

	if want.Mtime != got.Mtime || (want.Nsec >= 0 && want.Nsec != got.Nsec) {
		found.add("%s: mtime %d.%d, want %d.%d", path, got.Mtime, got.Nsec, want.Mtime, want.Nsec)
	}
}

// compareHardLinks checks that paths which are the same inode in the source tree are also the same
// one in the image.
func compareHardLinks(found *problems, want, got ext4img.Tree) {
	links := map[uint64][]string{}

	for path, entry := range want {
		if entry.Typ != 'd' && entry.Ino != 0 && got[path] != nil {
			links[entry.Ino] = append(links[entry.Ino], path)
		}
	}

	for _, paths := range links {
		for _, path := range paths[1:] {
			if got[path].Ino != got[paths[0]].Ino {
				found.add("hard links %s and %s aren't one inode", paths[0], path)
			}
		}
	}
}

// walkImage returns an image's contents as seen by the core.
func walkImage(t *testing.T, walker string, sector int, img string) ext4img.Tree {
	t.Helper()

	args := []string{img, "walk"}

	if sector != 0 {
		args = append([]string{"-s", strconv.Itoa(sector)}, args...)
	}

	stdout, stderr, code := runWalker(walker, nil, args...)

	if code != 0 {
		t.Fatalf("e4walk walk: exit %d\n%s", code, getTail(stderr))
	}

	tree, err := ext4img.ParseManifest(stdout)

	if err != nil {
		t.Fatal(err)
	}

	return tree
}

// compareTrees compares two ways of reading the same volume using the core.
func compareTrees(t *testing.T, what string, a, b ext4img.Tree, ignoreDirSize bool) {
	t.Helper()

	var found problems

	for path, entry := range a {
		if b[path] == nil {
			found.add("%s: %s only in the first", what, path)

			continue
		}

		first, second := *entry, *b[path]

		if first.Typ == 'd' && ignoreDirSize {
			// e2fsck -y adds an index to directories with several blocks that don't have one (pass 3A)
			first.Size, second.Size = 0, 0
		}

		if first != second {
			found.add("%s: %s differs:\n %+v\n %+v", what, path, *entry, *b[path])
		}
	}

	for path := range b {
		if a[path] == nil {
			found.add("%s: %s only in the second", what, path)
		}
	}

	found.report(t)
}

// checkTree compares the paths known to the model with the model, and all others with the original
// image.
func checkTree(t *testing.T, got, original ext4img.Tree, want map[string]*ext4img.Entry) {
	t.Helper()

	var found problems

	for path, entry := range want {
		if got[path] == nil {
			found.add("%s: missing", path)
		} else if entry != nil && !matchesModel(entry, got[path]) { // nil means that it's a directory in the original image
			found.add("%s:\n got  %s\n want %s", path, describeEntry(got[path]), describeEntry(entry))
		}
	}

	for path, entry := range got {
		if _, known := want[path]; known {
			continue
		}

		if original[path] == nil {
			found.add("%s: unexpected", path)
		} else if !isUnchanged(original[path], entry) {
			found.add("%s: an original file changed", path)
		}
	}

	for path := range original {
		if got[path] == nil {
			found.add("%s: an original file disappeared", path)
		}
	}

	found.report(t)
}

// matchesModel returns whether an entry is as expected by the model. This ignores the size of
// directories (-1) and times that the model doesn't know (0).
func matchesModel(want, got *ext4img.Entry) bool {
	normal := *got
	normal.Ino = want.Ino

	if want.Size < 0 {
		normal.Size = want.Size
	}

	if want.Typ == 'd' {
		normal.Content = want.Content
	}

	if want.Mtime == 0 {
		normal.Mtime, normal.Nsec = want.Mtime, want.Nsec
	}

	return normal == *want
}

func isUnchanged(original, got *ext4img.Entry) bool {
	return original.Typ == got.Typ && original.Content == got.Content && original.Xattrs == got.Xattrs &&
		(original.Size == got.Size || original.Typ == 'd')
}

func describeEntry(e *ext4img.Entry) string {
	return fmt.Sprintf("%c %o %d:%d links %d size %d %s %s mtime %d.%d",
		e.Typ, e.Perm, e.UID, e.GID, e.Links, e.Size, e.Content, e.Xattrs, e.Mtime, e.Nsec)
}
