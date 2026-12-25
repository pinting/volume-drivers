// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

func walkerRun(walker string, env []string, args ...string) (stdout, stderr string, code int) {
	cmd := exec.Command(walker, args...)
	cmd.Env = append(os.Environ(), env...)
	var so, se strings.Builder
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code = 0

	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		code = -1
	}

	return so.String(), se.String(), code
}

// writeScript puts the entries of a script into a file, and returns its path.
func writeScript(t *testing.T, path string, entries ...string) string {
	t.Helper()
	write(t, path, []byte(strings.Join(entries, "\n")+"\n"))

	return path
}

// runEntries has the core run a script on an image, where nothing may fail.
func runEntries(t *testing.T, walker, img string, entries ...string) string {
	t.Helper()

	return runScript(t, walker, img, strings.Join(entries, "\n")+"\n")
}

// fill gives the entries that allocate all of a volume to a file, in pieces of falling sizes.
func fill(largest, smallest int) (sc []string) {
	at := 0

	for n := largest; n >= smallest; n /= 2 {
		for range 3 {
			sc = append(sc, fmt.Sprintf("try falloc fill %d %d 0", at, n))
			at += largest
		}
	}

	return
}

func walkImage(t *testing.T, walker string, sector int, img string) ext4img.Tree {
	t.Helper()

	args := []string{img, "walk"}

	if sector != 0 {
		args = []string{"-s", strconv.Itoa(sector), img, "walk"}
	}

	out, se, code := walkerRun(walker, nil, args...)

	if code != 0 {
		t.Fatalf("e4walk walk: exit %d\n%s", code, tail(se))
	}

	tr, err := ext4img.ParseManifest(out)

	if err != nil {
		t.Fatal(err)
	}

	return tr
}

func fsck(t *testing.T, img, when string) {
	t.Helper()

	out, err := exec.Command("e2fsck", "-fn", img).CombinedOutput()

	if err != nil {
		t.Fatalf("e2fsck -fn after %s: %v\n%s", when, err, tail(string(out)))
	}
}

func treesEqual(t *testing.T, what string, a, b ext4img.Tree, ignoreDirSize bool) {
	t.Helper()

	bad := 0

	for p, x := range a {
		y := b[p]

		if y == nil {
			bad++

			if bad < 10 {
				t.Errorf("%s: %s only in the first", what, p)
			}

			continue
		}

		xx, yy := *x, *y

		if xx.Typ == 'd' && ignoreDirSize {
			xx.Size, yy.Size = 0, 0 // e2fsck -y indexes unindexed multi-block directories (pass 3A)
		}

		if xx != yy {
			bad++

			if bad < 10 {
				t.Errorf("%s: %s differs:\n %+v\n %+v", what, p, *x, *y)
			}
		}
	}

	for p := range b {
		if a[p] == nil {
			bad++

			if bad < 10 {
				t.Errorf("%s: %s only in the second", what, p)
			}
		}
	}
}

// checkTree checks the walk against the model (paths it knows) and the original image (the rest).
func checkTree(t *testing.T, got, orig ext4img.Tree, want map[string]*ext4img.Entry) {
	t.Helper()

	bad := 0
	report := func(f string, a ...interface{}) {
		bad++

		if bad <= 20 {
			t.Errorf(f, a...)
		}
	}

	for p, w := range want {
		g := got[p]

		if g == nil {
			report("%s: missing", p)

			continue
		}

		if w == nil {
			continue // a directory of the original image
		}

		if g.Typ != w.Typ || g.Perm != w.Perm || g.UID != w.UID || g.GID != w.GID || g.Links != w.Links ||
			(w.Size >= 0 && g.Size != w.Size) || (w.Typ != 'd' && g.Content != w.Content) || g.Xattrs != w.Xattrs ||
			(w.Mtime != 0 && (g.Mtime != w.Mtime || g.Nsec != w.Nsec)) {
			report("%s:\n got  %c %o %d:%d links %d size %d %s %s mtime %d.%d\n want %c %o %d:%d links %d size %d %s %s mtime %d.%d",
				p, g.Typ, g.Perm, g.UID, g.GID, g.Links, g.Size, g.Content, g.Xattrs, g.Mtime, g.Nsec,
				w.Typ, w.Perm, w.UID, w.GID, w.Links, w.Size, w.Content, w.Xattrs, w.Mtime, w.Nsec)
		}
	}

	for p, g := range got {
		if _, ok := want[p]; ok {
			continue
		}

		o := orig[p]

		if o == nil {
			report("%s: unexpected", p)

			continue
		}

		if o.Typ != g.Typ || o.Content != g.Content || o.Size != g.Size && o.Typ != 'd' || o.Xattrs != g.Xattrs {
			report("%s: an original file changed", p)
		}
	}

	for p := range orig {
		if got[p] == nil {
			report("%s: an original file disappeared", p)
		}
	}
}

// checkLinux compares what debugfs (Linux's reader) extracts from the model's subtree.
func checkLinux(t *testing.T, img, base string, m *model) {
	t.Helper()

	out := t.TempDir()
	src := "/"

	if base != "" {
		src = "/" + base
	}

	exec.Command("debugfs", "-R", fmt.Sprintf("rdump %q %s", src, out), img).CombinedOutput()
	// rdump keeps the modes: make everything readable
	filepath.Walk(out, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode()&os.ModeSymlink == 0 {
			if info.IsDir() {
				os.Chmod(p, 0755)
			} else {
				os.Chmod(p, 0644)
			}
		}

		return nil
	})

	root := out

	if base != "" {
		root = filepath.Join(out, filepath.Base(base))
	}

	start := m.root

	if base != "" {
		_, start, _ = m.lookup(base)
	}

	bad := 0
	var walk func(n *mnode, dir, rel string)
	walk = func(n *mnode, dir, rel string) {
		for name, c := range n.children {
			if c.foreign {
				continue
			}

			p := filepath.Join(dir, name)

			switch c.typ {
			case 'f':
				b, err := os.ReadFile(p)

				if err != nil || crcOf(b) != crcOf(c.data) || len(b) != len(c.data) {
					bad++

					if bad < 10 {
						t.Errorf("debugfs: %s/%s: %d bytes %s, want %d %s (%v)", rel, name, len(b), crcOf(b), len(c.data), crcOf(c.data), err)
					}
				}
			case 'l':
				tg, err := os.Readlink(p)

				if err != nil || tg != c.target {
					bad++

					if bad < 10 {
						t.Errorf("debugfs: %s/%s: link %q, want %q (%v)", rel, name, tg, c.target, err)
					}
				}
			case 'd':
				walk(c, p, rel+"/"+name)
			}
		}
	}

	walk(start, root, base)
}
