// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4unit tests WinExt4's ext4 core on the host: the core is built for Linux
// with the sanitizers (host/e4walk.c) and reads/writes images e2fsprogs made from a source
// tree, over a matrix of mkfs options; everything it reads and writes must match.
package ext4unit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

var (
	toolOnce sync.Once
	toolPath string
	toolErr  error
)

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// e4walk builds the walker once per test run.
func e4walk(t *testing.T) string {
	t.Helper()

	for _, tool := range []string{"gcc", "mkfs.ext4", "e2fsck", "debugfs"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("missing " + tool)
		}
	}

	toolOnce.Do(func() {
		dir := filepath.Join(repoRoot(), "build", "host_tests")

		if err := os.MkdirAll(dir, 0o755); err != nil {
			toolErr = err

			return
		}

		toolPath = filepath.Join(dir, "e4walk-asan")
		toolErr = ext4img.BuildWalker(repoRoot(), toolPath, "address,undefined")
	})

	if toolErr != nil {
		t.Fatal(toolErr)
	}

	return toolPath
}

// profileTests makes images of profiles for a test, whose source trees they share.
type profileTests struct {
	walker string
	root   string
	mu     sync.Mutex
	trees  map[string]string // by Profile.SourceKey
}

func newProfileTests(t *testing.T) *profileTests {
	t.Helper()

	walker := e4walk(t)
	dir, err := ext4img.CreateSourceRoot()

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { os.RemoveAll(dir) })

	return &profileTests{walker: walker, root: dir, trees: map[string]string{}}
}

// source makes (once) the source tree of a profile.
func (pt *profileTests) source(t *testing.T, p ext4img.Profile) string {
	t.Helper()
	pt.mu.Lock()
	defer pt.mu.Unlock()

	dir, ok := pt.trees[p.SourceKey()]

	if !ok {
		dir = filepath.Join(pt.root, p.SourceKey())

		if err := ext4img.CreateSource(dir, p.Source); err != nil {
			t.Fatal(err)
		}

		pt.trees[p.SourceKey()] = dir
	}

	return dir
}

// image makes the profile's image, img, and returns what the core sees in it.
func (pt *profileTests) image(t *testing.T, p ext4img.Profile, img string) ext4img.Tree {
	t.Helper()

	if err := ext4img.BuildImage(p, pt.source(t, p), img); err != nil {
		t.Fatal(err)
	}

	return walkImage(t, pt.walker, p.Sector, img)
}

// profilesNamed returns the profiles of these names.
func profilesNamed(t *testing.T, names []string) (profiles []ext4img.Profile) {
	t.Helper()

	for _, p := range ext4img.ListProfiles() {
		if slices.Contains(names, p.Name) {
			profiles = append(profiles, p)
		}
	}

	if len(profiles) != len(names) {
		t.Fatalf("%d of the %d profiles %v exist", len(profiles), len(names), names)
	}

	return
}

// keepWork says whether scripts and images are to be left for a look (WRITE_TEST_KEEP is the directory for them).
func keepWork() bool {
	return os.Getenv("WRITE_TEST_KEEP") != ""
}

// workDir is a temporary directory, or one that stays.
func workDir(t *testing.T, name string) string {
	t.Helper()

	if !keepWork() {
		return t.TempDir()
	}

	work := filepath.Join(os.Getenv("WRITE_TEST_KEEP"), name)

	os.RemoveAll(work)

	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}

	return work
}

// seedFrom moves a test's own seed by WRITE_TEST_SEED, for other runs than the usual one.
func seedFrom(own int) int64 {
	v, _ := strconv.ParseInt(os.Getenv("WRITE_TEST_SEED"), 10, 64)

	return int64(own) + v*7919
}

// envInt is a positive number from the environment, or usual.
func envInt(name string, usual int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}

	return usual
}

func write(t *testing.T, path string, data []byte) {
	t.Helper()

	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()

	b, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	return b
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	run(t, "cp", "--sparse=always", src, dst)
}

// needsMemory skips a test that writes tens of gigabytes of images, unless they are in memory (the host's, or the
// graphics card's) and not on an SSD.
func needsMemory(t *testing.T) {
	t.Helper()

	if ok, what := image.IsInMemory(os.TempDir()); !ok && os.Getenv("CRASH_TEST_ON_DISK") == "" {
		t.Skipf("%s is on a disk (%s): point TMPDIR at a tmpfs (or set CRASH_TEST_ON_DISK=1)", os.TempDir(), what)
	}
}

func run(t *testing.T, name string, args ...string) string {
	t.Helper()

	out, err := exec.Command(name, args...).CombinedOutput()

	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, tail(string(out)))
	}

	return string(out)
}

func tail(s string) string {
	if len(s) > 4000 {
		return "..." + s[len(s)-4000:]
	}

	return s
}

func crcOf(b []byte) string {
	return ext4img.ComputeCRC(b)
}

// expect reads the source tree as the core should see it.
func expect(t *testing.T, root string) ext4img.Tree {
	t.Helper()

	out := ext4img.Tree{}
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		rel, _ := filepath.Rel(root, p)

		if rel == "." {
			return nil
		}

		st := fi.Sys().(*syscall.Stat_t)
		e := &ext4img.Entry{Perm: uint32(st.Mode & 0o7777), UID: st.Uid, GID: st.Gid, Size: st.Size,
			Mtime: st.Mtim.Sec, Nsec: -1, Ino: st.Ino, Content: "-", Xattrs: "-"}

		switch st.Mode & syscall.S_IFMT {
		case syscall.S_IFREG:
			e.Typ = 'f'

			if e.Content, err = ext4img.ComputeFileCRC(p); err != nil {
				return err
			}
		case syscall.S_IFDIR:
			e.Typ = 'd'
			e.Size = -1 // directory sizes differ
		case syscall.S_IFLNK:
			e.Typ = 'l'
			target, _ := os.Readlink(p)
			e.Content = "->" + target
		case syscall.S_IFIFO:
			e.Typ = 'p'
			e.Size = 0
		}

		if e.Typ != 'l' {
			e.Xattrs = ext4img.ReadUserXattrs(p)
		}

		out[filepath.ToSlash(rel)] = e

		return nil
	})

	if err != nil {
		t.Fatal(err)
	}

	return out
}

func compare(t *testing.T, want, got ext4img.Tree) {
	t.Helper()

	var problems []string

	for p, w := range want {
		g, ok := got[p]

		if !ok {
			problems = append(problems, "missing: "+p)

			continue
		}

		diff := func(what string, a, b any) {
			problems = append(problems, fmt.Sprintf("%s: %s %v, want %v", p, what, b, a))
		}

		if w.Typ != g.Typ {
			diff("type", string(w.Typ), string(g.Typ))

			continue
		}

		if w.Perm != g.Perm {
			diff("permissions", fmt.Sprintf("%o", w.Perm), fmt.Sprintf("%o", g.Perm))
		}

		if w.UID != g.UID || w.GID != g.GID {
			diff("owner", fmt.Sprintf("%d:%d", w.UID, w.GID), fmt.Sprintf("%d:%d", g.UID, g.GID))
		}

		if w.Size >= 0 && w.Size != g.Size {
			diff("size", w.Size, g.Size)
		}

		if w.Content != g.Content {
			diff("content", w.Content, g.Content)
		}

		if w.Xattrs != g.Xattrs {
			diff("xattrs", w.Xattrs, g.Xattrs)
		}

		if w.Mtime != g.Mtime || (w.Nsec >= 0 && w.Nsec != g.Nsec) {
			diff("mtime", fmt.Sprintf("%d.%d", w.Mtime, w.Nsec), fmt.Sprintf("%d.%d", g.Mtime, g.Nsec))
		}
	}

	for p := range got {
		if _, ok := want[p]; !ok {
			problems = append(problems, "extra: "+p)
		}
	}

	// hard links: paths sharing an inode in the source share one in the image
	groups := map[uint64][]string{}

	for p, w := range want {
		if w.Typ != 'd' && w.Ino != 0 {
			groups[w.Ino] = append(groups[w.Ino], p)
		}
	}

	for _, g := range groups {
		if len(g) < 2 {
			continue
		}

		var ino uint64

		for i, p := range g {
			if e, ok := got[p]; ok {
				if i == 0 {
					ino = e.Ino
				} else if e.Ino != ino {
					problems = append(problems, fmt.Sprintf("hard links %v aren't one inode", g))
				}
			}
		}
	}

	sort.Strings(problems)

	if len(problems) > 30 {
		problems = append(problems[:30], fmt.Sprintf("... %d more", len(problems)-30))
	}

	for _, p := range problems {
		t.Error(p)
	}
}
