// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package image

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"volume-drivers.test/internal/common/pattern"
)

// Tree is a set of files. It maps the relative path (with slashes) to the SHA-256 in hex.
type Tree map[string]string

// AddPrefix returns the tree with dir/ added to all paths.
func (t Tree) AddPrefix(dir string) Tree {
	out := Tree{}

	for k, v := range t {
		out[dir+"/"+k] = v
	}

	return out
}

// MergeTrees combines trees, with later ones overriding earlier ones.
func MergeTrees(trees ...Tree) Tree {
	out := Tree{}

	for _, t := range trees {
		for k, v := range t {
			out[k] = v
		}
	}

	return out
}

// Files is a set of files, mapping names to contents.
type Files map[string][]byte

// Hash returns the hashes of the files.
func (f Files) Hash() Tree {
	t := Tree{}

	for k, v := range f {
		t[k] = HashBytes(v)
	}

	return t
}

// Write writes the files to dir. Names containing slashes go into subdirectories.
func (f Files) Write(dir string) error {
	for name, data := range f {
		p := filepath.Join(dir, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}

		if err := os.WriteFile(p, data, 0o644); err != nil {
			return err
		}
	}

	return nil
}

// WriteTemp writes the files to a new directory in parent, which the caller has to delete.
func (f Files) WriteTemp(parent string) (string, error) {
	dir, err := os.MkdirTemp(parent, "files-")

	if err != nil {
		return "", err
	}

	if err := f.Write(dir); err != nil {
		os.RemoveAll(dir)

		return "", err
	}

	return dir, nil
}

// ReadTree returns the hashes of all files below root on the host. For symlinks this is "symlink:"
// and the target instead. It leaves out the top-level directories in skip, ignoring case.
func ReadTree(root string, skip ...string) (Tree, error) {
	tree := Tree{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		name, err := filepath.Rel(root, path)

		if err != nil {
			return err
		}

		name = filepath.ToSlash(name)

		if entry.IsDir() {
			if slices.ContainsFunc(skip, func(dir string) bool { return strings.EqualFold(dir, name) }) {
				return filepath.SkipDir
			}

			return nil
		}

		hash, err := hashEntry(path, entry)

		if err != nil || hash == "" {
			return err
		}

		tree[name] = hash

		return nil
	})

	return tree, err
}

// hashEntry returns the value for a file in a tree, or "" if it's neither a file nor a symlink.
func hashEntry(path string, entry fs.DirEntry) (string, error) {
	if entry.Type().IsRegular() {
		return HashFile(path)
	}

	if entry.Type()&fs.ModeSymlink == 0 {
		return "", nil
	}

	target, err := os.Readlink(path)

	return "symlink:" + target, err
}

// WindowsDirs contains the directories that Windows creates itself in the root of a volume. These
// are ignored when comparing trees.
var WindowsDirs = []string{"System Volume Information", "$RECYCLE.BIN"}

// CreateTree replaces root with a tree of files, which is always the same for a given seed. It has
// sizes close to multiples of sectors and pages, Unicode and long names, and four directories of
// small files.
func CreateTree(root string, seed uint64) (Tree, error) {
	if err := os.RemoveAll(root); err != nil {
		return nil, err
	}

	tree := Tree{}

	for i, file := range listTreeFiles(seed) {
		path := filepath.Join(root, filepath.FromSlash(file.name))

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}

		data := pattern.Bytes(seed, uint64(10000+i), file.size)

		if err := os.WriteFile(path, data, 0o644); err != nil {
			return nil, err
		}

		tree[file.name] = HashBytes(data)
	}

	return tree, nil
}

type treeFile struct {
	name string
	size int
}

func listTreeFiles(seed uint64) []treeFile {
	var files []treeFile

	for _, size := range []int{
		0, 1, 511, 512, 513, 4095, 4096, 4097, 65535, 65536, 65537, 1048575, 1048576 + 3,
		7*int(MiB) + 17, 33*int(MiB) + 5,
	} {
		files = append(files, treeFile{name: fmt.Sprintf("size_%d.bin", size), size: size})
	}

	files = append(files, treeFile{name: "unicode_árvíztűrő_日本語_данные.txt", size: 12345})
	files = append(files, treeFile{name: "long_" + strings.Repeat("x", 200) + ".dat", size: 777})

	for dir := range 4 {
		for n := range 60 {
			files = append(files, treeFile{
				name: fmt.Sprintf("dir%d/sub%d/small_%03d.bin", dir, n%3, n),
				size: int(pattern.U64(seed, uint64(50000+dir*100+n)) % 20000),
			})
		}
	}

	return files
}

// CompareTrees returns the differences between the trees. Paths in got are allowed to be missing
// from expected if they start with one of ignore, or are in WindowsDirs.
func CompareTrees(expected, got Tree, ignore ...string) []string {
	var problems []string

	for name, hash := range expected {
		is, ok := got[name]

		if !ok {
			problems = append(problems, "missing: "+name)
		} else if is != hash {
			problems = append(problems, "content differs: "+name)
		}
	}

	ignore = append(slices.Clone(ignore), WindowsDirs...)

	for name := range got {
		_, ok := expected[name]
		allowed := slices.ContainsFunc(ignore, func(prefix string) bool { return strings.HasPrefix(name, prefix) })

		if !ok && !allowed {
			problems = append(problems, "unexpected: "+name)
		}
	}

	slices.Sort(problems)

	return problems
}
