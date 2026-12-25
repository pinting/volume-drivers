// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"sort"
	"strings"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// pat is e4walk's write pattern: byte o of a write with seed s.
func pat(seed uint32, o uint64) byte {
	v := uint32(o>>2)*2654435761 ^ seed*40503

	return byte(v >> (8 * (o & 3)))
}

type mnode struct {
	typ          byte // f d l c b p s
	perm         uint32
	uid, gid     uint32
	data         []byte
	target       string
	major, minor int
	xattrs       map[string][]byte
	children     map[string]*mnode
	mtime        int64 // set by utime (0: not compared)
	mnsec        int64
	names        int  // non-directories: their names
	foreign      bool // a directory of the original image: only our entries are modelled
}

type model struct {
	root    *mnode
	r       *rand.Rand
	bs      int
	maxData int64
	used    int64
	held    map[string]*mnode
	nameMax int
	xattrs  bool
	slowLnk int // longest symlink target
	devices bool
	extents bool
	nsec    bool // inodes keep nanoseconds (more than 128 bytes)
	project bool
}

func newDir(perm uint32) *mnode {
	return &mnode{typ: 'd', perm: perm, uid: 1000, gid: 1000, children: map[string]*mnode{}, xattrs: map[string][]byte{}}
}

// paths returns the model's paths matching filter, sorted for determinism.
func (m *model) paths(filter func(*mnode) bool) []string {
	var out []string
	var walk func(n *mnode, p string)
	walk = func(n *mnode, p string) {
		for name, c := range n.children {
			cp := name

			if p != "" {
				cp = p + "/" + name
			}

			if filter(c) {
				out = append(out, cp)
			}

			if c.typ == 'd' {
				walk(c, cp)
			}
		}
	}

	walk(m.root, "")
	sort.Strings(out)

	return out
}

func (m *model) lookup(p string) (*mnode, *mnode, string) {
	dir := m.root
	parts := strings.Split(p, "/")

	for _, part := range parts[:len(parts)-1] {
		c := dir.children[part]

		if c == nil || c.typ != 'd' {
			return nil, nil, ""
		}

		dir = c
	}

	last := parts[len(parts)-1]

	return dir, dir.children[last], last
}

func (m *model) pick(filter func(*mnode) bool) string {
	ps := m.paths(filter)

	if len(ps) == 0 {
		return ""
	}

	return ps[m.r.Intn(len(ps))]
}

var nameAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789-_.~ "

func (m *model) newName(dir *mnode) string {
	for {
		var n int

		switch k := m.r.Intn(20); {
		case k == 0:
			n = m.nameMax // the longest name
		case k < 3:
			n = 100 + m.r.Intn(m.nameMax-100)
		default:
			n = 1 + m.r.Intn(12)
		}

		b := make([]byte, n)

		for i := range b {
			b[i] = nameAlphabet[m.r.Intn(len(nameAlphabet)-1)] // no spaces: scripts split on them
		}

		name := string(b)

		if name == "." || name == ".." || dir.children[name] != nil {
			continue
		}

		return name
	}
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}

	return dir + "/" + name
}

func dirs(n *mnode) bool {
	return n.typ == 'd'
}
func files(n *mnode) bool {
	return n.typ == 'f'
}
func anyNode(n *mnode) bool {
	return true
}

func isBelow(m *model, anc, p string) bool {
	return p == anc || strings.HasPrefix(p, anc+"/")
}

func (m *model) isHeld(n *mnode) bool {
	for _, h := range m.held {
		if h == n {
			return true
		}
	}

	return false
}

// release lets go of a held file, whose data is gone if it has no name left.
func (m *model) release(p string) {
	n := m.held[p]

	delete(m.held, p)

	if n.names == 0 && !m.isHeld(n) {
		m.used -= int64(len(n.data))
	}
}

// releaseAll appends the release of all held files to a script (in the same order each time, as a seed is to give the
// same script).
func (m *model) releaseAll(sc *[]string) {
	for _, p := range slices.Sorted(maps.Keys(m.held)) {
		*sc = append(*sc, "release "+p)

		m.release(p)
	}
}

// clone copies the model, keeping hard links shared.
func (m *model) clone(r *rand.Rand) *model {
	seen := map[*mnode]*mnode{}
	var cp func(n *mnode) *mnode
	cp = func(n *mnode) *mnode {
		if c, ok := seen[n]; ok {
			return c
		}

		c := *n
		seen[n] = &c
		c.data = append([]byte(nil), n.data...)
		c.xattrs = map[string][]byte{}

		for k, v := range n.xattrs {
			c.xattrs[k] = append([]byte(nil), v...)
		}

		if n.children != nil {
			c.children = map[string]*mnode{}

			for k, v := range n.children {
				c.children[k] = cp(v)
			}
		}

		return &c
	}

	nm := *m
	nm.root = cp(m.root)
	nm.r = r
	nm.held = map[string]*mnode{}

	for k, v := range m.held {
		nm.held[k] = cp(v)
	}

	return &nm
}

// manifest converts the model to manifest entries (directories: no size).
func (m *model) manifest() map[string]*ext4img.Entry {
	out := map[string]*ext4img.Entry{}
	var walk func(n *mnode, p string)
	walk = func(n *mnode, p string) {
		for name, c := range n.children {
			cp := join(p, name)
			e := &ext4img.Entry{Typ: c.typ, Perm: c.perm, UID: c.uid, GID: c.gid, Mtime: c.mtime, Nsec: c.mnsec}

			switch c.typ {
			case 'f':
				e.Size = int64(len(c.data))
				e.Content = crcOf(c.data)
				e.Links = uint32(c.names)
			case 'l':
				e.Size = int64(len(c.target))
				e.Content = "->" + c.target
				e.Links = uint32(c.names)
			case 'c', 'b':
				e.Content = fmt.Sprintf("%d,%d", c.major, c.minor)
				e.Links = uint32(c.names)
			case 'd':
				sub := 0

				for _, cc := range c.children {
					if cc.typ == 'd' {
						sub++
					}
				}

				e.Links = uint32(2 + sub)
				e.Size = -1
			default:
				e.Content = "-"
				e.Links = uint32(c.names)
			}

			var xs []string

			for k, v := range c.xattrs {
				if strings.HasPrefix(k, "user.") {
					xs = append(xs, fmt.Sprintf("%s=%d:%s", k, len(v), crcOf(v)))
				}
			}

			sort.Strings(xs)

			e.Xattrs = "-"

			if len(xs) > 0 {
				e.Xattrs = strings.Join(xs, ";")
			}

			if c.foreign {
				e = nil
			}

			out[cp] = e

			if c.typ == 'd' {
				walk(c, cp)
			}
		}
	}

	walk(m.root, "")

	return out
}

// metaOf is what a power cut must keep exactly: everything but file contents, times and
// xattrs (xattr outcomes are settled after a run).
func metaOf(e *ext4img.Entry) string {
	switch e.Typ {
	case 'd':
		return fmt.Sprintf("d %o %d:%d %d", e.Perm, e.UID, e.GID, e.Links)
	case 'f':
		return fmt.Sprintf("f %o %d:%d %d %d", e.Perm, e.UID, e.GID, e.Links, e.Size)
	}

	return fmt.Sprintf("%c %o %d:%d %d %s", e.Typ, e.Perm, e.UID, e.GID, e.Links, e.Content)
}

func (m *model) metaSnapshot() map[string]string {
	out := map[string]string{}

	for p, e := range m.manifest() {
		if e != nil {
			out[p] = metaOf(e)
		}
	}

	return out
}

func diffMeta(want, got map[string]string) []string {
	var d []string

	for p, w := range want {
		if g, ok := got[p]; !ok {
			d = append(d, "missing "+p)
		} else if g != w {
			d = append(d, fmt.Sprintf("%s: got %q want %q", p, g, w))
		}
	}

	for p := range got {
		if _, ok := want[p]; !ok {
			d = append(d, "unexpected "+p)
		}
	}

	sort.Strings(d)

	return d
}
