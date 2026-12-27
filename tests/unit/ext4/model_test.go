// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"fmt"
	"maps"
	"math/rand"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// createPattern returns what a write of e4walk with a seed puts at an offset of a file.
func createPattern(seed uint32, offset int64, length int) []byte {
	pattern := make([]byte, length)

	for i := range pattern {
		at := uint64(offset) + uint64(i)
		word := uint32(at>>2)*2654435761 ^ seed*40503
		pattern[i] = byte(word >> (8 * (at & 3)))
	}

	return pattern
}

type node struct {
	typ          byte // f d l c b p s
	perm         uint32
	uid, gid     uint32
	data         []byte
	target       string
	major, minor int
	xattrs       map[string][]byte
	children     map[string]*node
	mtime        int64 // set by utime (0: not compared)
	mtimeNsec    int64
	names        int             // non-directories: their names
	foreign      bool            // a directory of the original image: only our entries are modelled
	taken        map[string]bool // in lower case, the names the original image has in it
}

type model struct {
	root      *node
	random    *rand.Rand
	blockSize int
	maxData   int64
	used      int64
	held      map[string]*node
	nameMax   int
	xattrs    bool
	targetMax int // longest symlink target
	devices   bool
	extents   bool
	nsec      bool // inodes keep nanoseconds (more than 128 bytes)
	project   bool
}

// newModel returns the model of an image with nothing but its folders in it, near the root, to be written to.
func newModel(p ext4img.Profile, img string, original ext4img.Tree, seed int64) *model {
	features, _ := exec.Command("dumpe2fs", "-h", img).CombinedOutput()
	blockSize := 4096

	if i := slices.Index(p.Mkfs, "-b"); i >= 0 {
		blockSize, _ = strconv.Atoi(p.Mkfs[i+1])
	}

	m := &model{
		root:      newFolder(0o755),
		random:    rand.New(rand.NewSource(seed)),
		blockSize: blockSize,
		maxData:   int64(p.SizeMB) << 20 / 4,
		held:      map[string]*node{},
		nameMax:   255,
		xattrs:    true,
		targetMax: min(blockSize-1, 3000),
		devices:   true,
		extents:   bytes.Contains(features, []byte(" extent")),
		nsec:      !regexp.MustCompile(`Inode size:\s+128\n`).Match(features),
		project:   bytes.Contains(features, []byte(" project")),
	}

	m.root.foreign = true

	for path, entry := range original {
		if entry.Typ == 'd' && strings.Count(path, "/") <= 1 {
			m.addForeign(path, entry.Perm)
		}
	}

	for path := range original {
		m.addTaken(path)
	}

	return m
}

// addForeign adds a folder of the original image, and those above it.
func (m *model) addForeign(path string, perm uint32) {
	folder := m.root

	for _, name := range strings.Split(path, "/") {
		child := folder.children[name]

		if child == nil {
			child = newFolder(perm)
			child.foreign = true
			folder.children[name] = child
		}

		folder = child
	}
}

// addTaken notes the name of an entry of the original image, which the model doesn't know if it isn't a folder.
func (m *model) addTaken(path string) {
	folder := m.root
	names := strings.Split(path, "/")
	last := len(names) - 1

	for _, name := range names[:last] {
		folder = folder.children[name]

		if folder == nil {
			return // too deep: nothing is written there
		}
	}

	if folder.taken == nil {
		folder.taken = map[string]bool{}
	}

	folder.taken[strings.ToLower(names[last])] = true
}

func newFolder(perm uint32) *node {
	folder := newNode('d')
	folder.perm = perm
	folder.children = map[string]*node{}

	return folder
}

// newNode returns what the core makes for user 1000, with one name.
func newNode(typ byte) *node {
	return &node{
		typ:    typ,
		perm:   0o644,
		uid:    1000,
		gid:    1000,
		xattrs: map[string][]byte{},
		names:  1,
	}
}

// listPaths returns the model's listPaths matching filter, sorted for determinism.
func (m *model) listPaths(filter func(*node) bool) []string {
	var paths []string

	m.root.walk("", func(path string, n *node) {
		if filter(n) {
			paths = append(paths, path)
		}
	})

	sort.Strings(paths)

	return paths
}

// walk visits all that is in a folder, at a path ("": the root's), in no order.
func (n *node) walk(path string, visit func(path string, n *node)) {
	for name, child := range n.children {
		visit(joinPath(path, name), child)
		child.walk(joinPath(path, name), visit)
	}
}

func (m *model) lookup(p string) (*node, *node, string) {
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

func (m *model) pickPath(filter func(*node) bool) string {
	ps := m.listPaths(filter)

	if len(ps) == 0 {
		return ""
	}

	return ps[m.random.Intn(len(ps))]
}

func (m *model) findName(folder *node) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789-_.~" // (no spaces: scripts split on them)

	for {
		var length int

		switch k := m.random.Intn(20); {
		case k == 0:
			length = m.nameMax // the longest name
		case k < 3:
			length = 100 + m.random.Intn(m.nameMax-100)
		default:
			length = 1 + m.random.Intn(12)
		}

		name := m.createText(alphabet, length)

		if name != "." && name != ".." && folder.children[name] == nil && !folder.taken[name] {
			return name
		}
	}
}

func (m *model) createText(alphabet string, length int) string {
	text := make([]byte, length)

	for i := range text {
		text[i] = alphabet[m.random.Intn(len(alphabet))]
	}

	return string(text)
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}

	return dir + "/" + name
}

func isFolder(n *node) bool {
	return n.typ == 'd'
}

func isFile(n *node) bool {
	return n.typ == 'f'
}

func isAny(n *node) bool {
	return true
}

func isBelow(folder, path string) bool {
	return path == folder || strings.HasPrefix(path, folder+"/")
}

func (m *model) isHeld(n *node) bool {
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
	seen := map[*node]*node{}
	var cp func(n *node) *node
	cp = func(n *node) *node {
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
			c.children = map[string]*node{}

			for k, v := range n.children {
				c.children[k] = cp(v)
			}
		}

		return &c
	}

	nm := *m
	nm.root = cp(m.root)
	nm.random = r
	nm.held = map[string]*node{}

	for k, v := range m.held {
		nm.held[k] = cp(v)
	}

	return &nm
}

// createManifest converts the model to manifest entries; nil for those of the original image.
func (m *model) createManifest() map[string]*ext4img.Entry {
	entries := map[string]*ext4img.Entry{}

	m.root.walk("", func(path string, n *node) {
		entries[path] = n.createEntry()
	})

	return entries
}

func (n *node) createEntry() *ext4img.Entry {
	if n.foreign {
		return nil
	}

	entry := &ext4img.Entry{
		Typ:     n.typ,
		Perm:    n.perm,
		UID:     n.uid,
		GID:     n.gid,
		Links:   uint32(n.names),
		Mtime:   n.mtime,
		Nsec:    n.mtimeNsec,
		Content: "-",
		Xattrs:  n.describeXattrs(),
	}

	switch n.typ {
	case 'f':
		entry.Size = int64(len(n.data))
		entry.Content = crcOf(n.data)
	case 'l':
		entry.Size = int64(len(n.target))
		entry.Content = "->" + n.target
	case 'c', 'b':
		entry.Content = fmt.Sprintf("%d,%d", n.major, n.minor)
	case 'd':
		entry.Size = -1
		entry.Links = 2 // (its own two names, and one in each folder below it)

		for _, child := range n.children {
			if child.typ == 'd' {
				entry.Links++
			}
		}
	}

	return entry
}

// describeXattrs gives the user's ones as the walker prints them.
func (n *node) describeXattrs() string {
	var list []string

	for name, value := range n.xattrs {
		if strings.HasPrefix(name, "user.") {
			list = append(list, fmt.Sprintf("%s=%d:%s", name, len(value), crcOf(value)))
		}
	}

	if len(list) == 0 {
		return "-"
	}

	sort.Strings(list)

	return strings.Join(list, ";")
}

// describeMeta is what a power cut must keep exactly: everything but file contents, times and
// xattrs (xattr outcomes are settled after a run).
func describeMeta(e *ext4img.Entry) string {
	switch e.Typ {
	case 'd':
		return fmt.Sprintf("d %o %d:%d %d", e.Perm, e.UID, e.GID, e.Links)
	case 'f':
		return fmt.Sprintf("f %o %d:%d %d %d", e.Perm, e.UID, e.GID, e.Links, e.Size)
	}

	return fmt.Sprintf("%c %o %d:%d %d %s", e.Typ, e.Perm, e.UID, e.GID, e.Links, e.Content)
}

func (m *model) describeAll() map[string]string {
	out := map[string]string{}

	for p, e := range m.createManifest() {
		if e != nil {
			out[p] = describeMeta(e)
		}
	}

	return out
}

func compareMeta(want, got map[string]string) []string {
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
