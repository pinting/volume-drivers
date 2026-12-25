// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
)

// Restore extracts all files of all subvolumes into a new directory under work, which the caller deletes.
func Restore(img, work string) (string, error) {
	out, err := os.MkdirTemp(work, "btrfsx-")

	if err != nil {
		return "", err
	}

	if _, err := hostexec.Must(nil, "btrfs", "restore", "-S", "-s", img, out); err != nil {
		os.RemoveAll(out)

		return "", err
	}

	return out, nil
}

var (
	itemRE    = regexp.MustCompile(`^\titem \d+ key \((\S+) (\S+) (\S+)\)`)
	inodeRE   = regexp.MustCompile(`^\t\tblock group \d+ mode (\d+) links \d+ uid (\d+) gid (\d+) rdev (\d+)`)
	sizeRE    = regexp.MustCompile(`^\t\tgeneration \d+ transid \d+ size (\d+) `)
	mtimeRE   = regexp.MustCompile(`^\t\tmtime (\d+\.\d+) `)
	refRE     = regexp.MustCompile(`^\t\tindex \d+ namelen \d+ name: (.*)$`)
	backrefRE = regexp.MustCompile(`^\t\troot backref key dirid \d+ sequence \d+ name (.*)$`)
)

// DumpTree returns the lines btrfs-progs prints of a tree ("chunk", "5") of a file system on these devices.
func DumpTree(tree string, devices ...string) ([]string, error) {
	r, err := hostexec.Must(nil, append([]string{"btrfs", "inspect-internal", "dump-tree", "-t", tree}, devices...)...)

	return strings.Split(string(r.Stdout), "\n"), err
}

// item is one of a tree: its key, and the lines that btrfs-progs prints of its contents.
type item struct {
	object, kind, offset string
	lines                []string
}

func dumpItems(tree string, devices ...string) (items []item, err error) {
	lines, err := DumpTree(tree, devices...)

	for _, l := range lines {
		if m := itemRE.FindStringSubmatch(l); m != nil {
			items = append(items, item{object: m[1], kind: m[2], offset: m[3]})
		} else if len(items) > 0 {
			last := &items[len(items)-1]
			last.lines = append(last.lines, l)
		}
	}

	return items, err
}

// root is what the tree of roots has of a subvolume.
type root struct{ name, uuid, received, ctransid, rtransid string }

// readRoots reads the tree of roots: the subvolumes by the number of their tree.
func readRoots(img string) (map[string]*root, error) {
	items, err := dumpItems("1", img)
	roots := map[string]*root{}

	for _, it := range items {
		if it.kind != "ROOT_ITEM" && it.kind != "ROOT_BACKREF" {
			continue
		}

		r := roots[it.object]

		if r == nil {
			r = &root{}
			roots[it.object] = r
		}

		for _, l := range it.lines {
			f := strings.Fields(l)

			if m := backrefRE.FindStringSubmatch(l); m != nil {
				r.name = unescape(m[1])
			} else if len(f) == 2 && f[0] == "uuid" {
				r.uuid = f[1]
			} else if len(f) == 2 && f[0] == "received_uuid" {
				r.received = f[1]
			} else if len(f) == 8 && f[0] == "ctransid" {
				r.ctransid, r.rtransid = f[1], f[7]
			}
		}
	}

	return roots, err
}

// ReadSubvolumes reads everything there is to know about the subvolumes of an image: names, links and metadata from
// btrfs-progs' dump of the trees, the files' contents from what Restore has made of the image.
func ReadSubvolumes(img, restored string, names ...string) (map[string]*Subvolume, error) {
	roots, err := readRoots(img)

	if err != nil {
		return nil, err
	}

	out := map[string]*Subvolume{}

	for id, r := range roots {
		if !slices.Contains(names, r.name) {
			continue
		}

		s := &Subvolume{Name: r.name, UUID: strings.ReplaceAll(r.uuid, "-", "")}

		if r.rtransid != "0" {
			s.UUID = strings.ReplaceAll(r.received, "-", "")
		}

		if s.CTransID, err = strconv.ParseUint(r.ctransid, 10, 64); err == nil {
			s.Root, err = readTree(img, id, filepath.Join(restored, r.name))
		}

		if err != nil {
			return nil, fmt.Errorf("subvolume %s: %w", r.name, err)
		}

		out[r.name] = s
	}

	for _, name := range names {
		if out[name] == nil {
			return nil, fmt.Errorf("there's no subvolume %s", name)
		}
	}

	return out, nil
}

// readTree reads a subvolume's tree, and the files' contents from the directory it was restored to.
func readTree(img, id, restored string) (*Node, error) {
	items, err := dumpItems(id, img)

	if err != nil {
		return nil, err
	}

	nodes := map[string]*Node{}

	for _, it := range items {
		n := nodes[it.object]

		switch it.kind {
		case "INODE_ITEM":
			nodes[it.object], err = inode(it)
		case "INODE_EXTREF":
			err = errors.New("more links than this reads")
		case "XATTR_ITEM":
			err = n.readXattrs(it)
		}

		if err != nil {
			return nil, fmt.Errorf("inode %s of tree %s: %w", it.object, id, err)
		}
	}

	for _, it := range items {
		if it.kind != "INODE_REF" || it.object == it.offset { // (the root directory is its own parent)
			continue
		}

		dir := nodes[it.offset]

		if dir == nil || dir.Entries == nil {
			return nil, fmt.Errorf("inode %s of tree %s is in %s, which isn't a directory", it.object, id, it.offset)
		}

		for _, l := range it.lines {
			if m := refRE.FindStringSubmatch(l); m != nil {
				dir.Entries[unescape(m[1])] = nodes[it.object]
			}
		}
	}

	top := nodes["256"]

	if top == nil {
		return nil, fmt.Errorf("tree %s has no root directory", id)
	}

	return top, top.readContents(restored)
}

var nodeTypes = map[uint64]byte{0o10: 'f', 0o4: 'd', 0o12: 'l', 0o2: 'c', 0o6: 'b', 0o1: 'p', 0o14: 's'}

// inode makes a node of an INODE_ITEM.
func inode(it item) (n *Node, err error) {
	n = &Node{Xattrs: map[string]string{}}
	num := func(s string, base int) uint64 {
		v, e := strconv.ParseUint(s, base, 64)
		err = errors.Join(err, e)

		return v
	}

	for _, l := range it.lines {
		if m := sizeRE.FindStringSubmatch(l); m != nil {
			n.Size = int64(num(m[1], 10))
		} else if m := mtimeRE.FindStringSubmatch(l); m != nil {
			n.Mtime = m[1]
		} else if m := inodeRE.FindStringSubmatch(l); m != nil {
			mode, rdev := num(m[1], 8), num(m[4], 10)
			n.Type, n.Mode = nodeTypes[mode>>12], uint32(mode&0o7777)
			n.UID, n.GID = num(m[2], 10), num(m[3], 10)

			if n.Type == 'c' || n.Type == 'b' {
				n.Major, n.Minor = rdev>>20, rdev&0xFFFFF
			}
		}
	}

	switch n.Type {
	case 'd':
		n.Entries = map[string]*Node{}
	case 0:
		err = errors.Join(err, errors.New("no mode, or an unknown one"))
	}

	return n, err
}

func (n *Node) readXattrs(it item) error {
	if n == nil {
		return errors.New("an xattr, but no inode")
	}

	var name string

	for _, l := range it.lines {
		if v, ok := strings.CutPrefix(l, "\t\tname: "); ok {
			name = unescape(v)
			n.Xattrs[name] = ""
		} else if v, ok := strings.CutPrefix(l, "\t\tdata "); ok {
			n.Xattrs[name] = unescape(v)
		}
	}

	return nil
}

// readContents completes a node, and all below it, with what was restored of it to path.
func (n *Node) readContents(path string) (err error) {
	switch n.Type {
	case 'f':
		n.Hash, err = image.FileSHA256(path)
	case 'l':
		n.Target, err = os.Readlink(path)
	default:
		n.Size = 0 // (a directory's is that of its names, and the receiver's business)
	}

	for name, e := range n.Entries {
		if err == nil {
			err = e.readContents(filepath.Join(path, name))
		}
	}

	return err
}

// Find returns what's at a path, or nil.
func (s *Subvolume) Find(path string) *Node {
	n, err := s.find(path)

	if err != nil {
		return nil
	}

	return n
}

// unescape undoes what btrfs-progs does to print names and values.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}

	var b strings.Builder

	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])

			continue
		}

		i++

		if at := strings.IndexByte("abefnrtv", s[i]); at >= 0 {
			b.WriteByte("\a\b\x1b\f\n\r\t\v"[at])
		} else if v, err := strconv.ParseUint(s[i:min(i+3, len(s))], 8, 8); err == nil && i+3 <= len(s) {
			b.WriteByte(byte(v))

			i += 2
		} else {
			b.WriteByte(s[i])
		}
	}

	return b.String()
}

// DumpStream has btrfs receive read a stream, checksums and all, without receiving it, and returns how many commands
// of each kind it saw.
func DumpStream(path string) (Commands, error) {
	r, err := hostexec.Must(nil, "btrfs", "receive", "--dump", "-f", path)

	if err != nil {
		return nil, err
	}

	c := Commands{}

	for _, l := range strings.Split(string(r.Stdout), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			c[f[0]]++
		}
	}

	return c, nil
}
