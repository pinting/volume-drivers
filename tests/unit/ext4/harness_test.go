// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4unit tests WinExt4's ext4 core on the host: the core is built for Linux
// with the sanitizers (host/e4walk.c) and reads/writes images e2fsprogs made from a source
// tree, over a matrix of mkfs options; everything it reads and writes must match.
package ext4unit

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// sources is a directory for source trees.
func sources(t *testing.T) string {
	t.Helper()
	dir, err := ext4img.SourceRoot()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// needsMemory skips a test that writes tens of gigabytes of images, unless they are in memory (the host's, or the
// graphics card's) and not on an SSD.
func needsMemory(t *testing.T) {
	t.Helper()
	if ok, what := image.InMemory(os.TempDir()); !ok && os.Getenv("CRASH_TEST_ON_DISK") == "" {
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

type entry struct {
	typ     byte // f d l c b p s
	perm    uint32
	uid     uint32
	gid     uint32
	size    int64
	content string // crc32c, or ->target, or major,minor
	xattrs  string // user.* only, sorted
	mtime   int64
	nsec    int64 // -1: don't compare
	ino     uint64
}

type tree map[string]*entry

func crcOf(b []byte) string { return ext4img.CrcOf(b) }

// expect reads the source tree as the core should see it.
func expect(t *testing.T, root string) tree {
	t.Helper()
	out := tree{}
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "." {
			return nil
		}
		st := fi.Sys().(*syscall.Stat_t)
		e := &entry{perm: uint32(st.Mode & 0o7777), uid: st.Uid, gid: st.Gid, size: st.Size,
			mtime: st.Mtim.Sec, nsec: -1, ino: st.Ino, content: "-", xattrs: "-"}
		switch st.Mode & syscall.S_IFMT {
		case syscall.S_IFREG:
			e.typ = 'f'
			if e.content, err = ext4img.CrcOfFile(p); err != nil {
				return err
			}
		case syscall.S_IFDIR:
			e.typ = 'd'
			e.size = -1 // directory sizes differ
		case syscall.S_IFLNK:
			e.typ = 'l'
			target, _ := os.Readlink(p)
			e.content = "->" + target
		case syscall.S_IFIFO:
			e.typ = 'p'
			e.size = 0
		}
		if e.typ != 'l' {
			e.xattrs = ext4img.UserXattrs(p)
		}
		out[filepath.ToSlash(rel)] = e
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// parse reads e4walk's manifest.
func parse(t *testing.T, out string) tree {
	t.Helper()
	tr := tree{}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 11 {
			t.Fatalf("bad manifest line %q", sc.Text())
		}
		perm, _ := strconv.ParseUint(f[2], 8, 32)
		uid, _ := strconv.ParseUint(f[3], 10, 32)
		gid, _ := strconv.ParseUint(f[4], 10, 32)
		ino, _ := strconv.ParseUint(f[5], 10, 64)
		size, _ := strconv.ParseInt(f[6], 10, 64)
		sec, nsec, _ := strings.Cut(f[9], ".")
		s, _ := strconv.ParseInt(sec, 10, 64)
		ns, _ := strconv.ParseInt(nsec, 10, 64)
		e := &entry{typ: f[1][0], perm: uint32(perm), uid: uint32(uid), gid: uint32(gid), ino: ino, size: size,
			content: f[7], xattrs: ext4img.UserOnly(f[8]), mtime: s, nsec: ns}
		tr[f[0]] = e
	}
	return tr
}

func compare(t *testing.T, want, got tree) {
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
		if w.typ != g.typ {
			diff("type", string(w.typ), string(g.typ))
			continue
		}
		if w.perm != g.perm {
			diff("permissions", fmt.Sprintf("%o", w.perm), fmt.Sprintf("%o", g.perm))
		}
		if w.uid != g.uid || w.gid != g.gid {
			diff("owner", fmt.Sprintf("%d:%d", w.uid, w.gid), fmt.Sprintf("%d:%d", g.uid, g.gid))
		}
		if w.size >= 0 && w.size != g.size {
			diff("size", w.size, g.size)
		}
		if w.content != g.content {
			diff("content", w.content, g.content)
		}
		if w.xattrs != g.xattrs {
			diff("xattrs", w.xattrs, g.xattrs)
		}
		if w.mtime != g.mtime || (w.nsec >= 0 && w.nsec != g.nsec) {
			diff("mtime", fmt.Sprintf("%d.%d", w.mtime, w.nsec), fmt.Sprintf("%d.%d", g.mtime, g.nsec))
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
		if w.typ != 'd' && w.ino != 0 {
			groups[w.ino] = append(groups[w.ino], p)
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
					ino = e.ino
				} else if e.ino != ino {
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
