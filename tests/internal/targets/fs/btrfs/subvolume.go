// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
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

// ReadSubvolumes reads everything there is to know about the subvolumes of an image: names, links and metadata from
// btrfs-progs' dump of the trees, the files' contents from what Restore has made of the image.
func ReadSubvolumes(img, restored string, names ...string) (map[string]*Subvolume, error) {
	lines, err := DumpTree("1", img)
	if err != nil {
		return nil, err
	}
	type root struct{ name, uuid, received, ctransid, rtransid string }
	roots := map[string]*root{}
	var cur *root
	for _, l := range lines {
		if m := itemRE.FindStringSubmatch(l); m != nil {
			cur = nil
			if m[2] == "ROOT_ITEM" || m[2] == "ROOT_BACKREF" {
				if roots[m[1]] == nil {
					roots[m[1]] = &root{}
				}
				cur = roots[m[1]]
			}
			continue
		}
		if cur == nil {
			continue
		}
		f := strings.Fields(l)
		if m := backrefRE.FindStringSubmatch(l); m != nil {
			cur.name = unescape(m[1])
		} else if len(f) == 2 && f[0] == "uuid" {
			cur.uuid = f[1]
		} else if len(f) == 2 && f[0] == "received_uuid" {
			cur.received = f[1]
		} else if len(f) == 8 && f[0] == "ctransid" {
			cur.ctransid, cur.rtransid = f[1], f[7]
		}
	}
	out := map[string]*Subvolume{}
	for id, r := range roots {
		for _, name := range names {
			if r.name != name {
				continue
			}
			s := &Subvolume{Name: name, UUID: strings.ReplaceAll(r.uuid, "-", "")}
			if r.rtransid != "0" {
				s.UUID = strings.ReplaceAll(r.received, "-", "")
			}
			if s.CTransID, err = strconv.ParseUint(r.ctransid, 10, 64); err != nil {
				return nil, fmt.Errorf("subvolume %s: %w", name, err)
			}
			if err := s.read(img, id, filepath.Join(restored, name)); err != nil {
				return nil, fmt.Errorf("subvolume %s: %w", name, err)
			}
			out[name] = s
		}
	}
	for _, name := range names {
		if out[name] == nil {
			return nil, fmt.Errorf("there's no subvolume %s", name)
		}
	}
	return out, nil
}

func (s *Subvolume) read(img, id, restored string) error {
	lines, err := DumpTree(id, img)
	if err != nil {
		return err
	}
	type ref struct{ ino, dir, name string }
	var refs []ref
	nodes := map[string]*Node{}
	var key []string // of the item the line belongs to
	var n *Node
	var xattr string
	num := func(s string, base int) uint64 {
		v, e := strconv.ParseUint(s, base, 64)
		if e != nil {
			err = e
		}
		return v
	}
	for _, l := range lines {
		if m := itemRE.FindStringSubmatch(l); m != nil {
			key = m[1:]
			if key[1] == "INODE_ITEM" {
				nodes[key[0]] = &Node{Xattrs: map[string]string{}}
			}
			if key[1] == "INODE_EXTREF" {
				return fmt.Errorf("inode %s has more links than this reads", key[0])
			}
			n = nodes[key[0]]
			continue
		}
		if n == nil {
			continue
		}
		switch key[1] {
		case "INODE_ITEM":
			if m := sizeRE.FindStringSubmatch(l); m != nil {
				n.Size = int64(num(m[1], 10))
			} else if m := mtimeRE.FindStringSubmatch(l); m != nil {
				n.Mtime = m[1]
			} else if m := inodeRE.FindStringSubmatch(l); m != nil {
				mode, rdev := num(m[1], 8), num(m[4], 10)
				n.Type = map[uint64]byte{0o10: 'f', 0o4: 'd', 0o12: 'l', 0o2: 'c', 0o6: 'b', 0o1: 'p', 0o14: 's'}[mode>>12]
				n.Mode, n.UID, n.GID = uint32(mode&0o7777), num(m[2], 10), num(m[3], 10)
				switch n.Type {
				case 'c', 'b':
					n.Major, n.Minor = rdev>>20, rdev&0xFFFFF
				case 'd':
					n.Entries = map[string]*Node{}
				case 0:
					return fmt.Errorf("inode %s: mode %o", key[0], mode)
				}
			}
		case "INODE_REF":
			if m := refRE.FindStringSubmatch(l); m != nil && key[0] != key[2] {
				refs = append(refs, ref{key[0], key[2], unescape(m[1])})
			}
		case "XATTR_ITEM":
			if v, ok := strings.CutPrefix(l, "\t\tname: "); ok {
				xattr = unescape(v)
				n.Xattrs[xattr] = ""
			} else if v, ok := strings.CutPrefix(l, "\t\tdata "); ok {
				n.Xattrs[xattr] = unescape(v)
			}
		}
	}
	for _, r := range refs {
		d := nodes[r.dir]
		if d == nil || d.Entries == nil {
			return fmt.Errorf("inode %s is in %s, which isn't a directory", r.ino, r.dir)
		}
		d.Entries[r.name] = nodes[r.ino]
	}
	if s.Root = nodes["256"]; s.Root == nil || err != nil {
		return fmt.Errorf("can't read the dump of tree %s: %v", id, err)
	}
	var contents func(dir string, d *Node) error
	contents = func(dir string, d *Node) (err error) {
		for name, e := range d.Entries {
			p := filepath.Join(dir, name)
			switch e.Type {
			case 'd':
				e.Size = 0 // (that of its names, and the receiver's business)
				err = contents(p, e)
			case 'f':
				e.Hash, err = image.FileSHA256(p)
			case 'l':
				e.Target, err = os.Readlink(p)
			case 's', 'p', 'c', 'b':
				e.Size = 0
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	s.Root.Size = 0
	return contents(restored, s.Root)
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
	r, err := hostexec.Run(nil, 0, "btrfs", "receive", "--dump", "-f", path)
	if err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("btrfs receive --dump: %s", report.Tail(r.Output(), 1500))
	}
	c := Commands{}
	for _, l := range strings.Split(string(r.Stdout), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			c[f[0]]++
		}
	}
	return c, nil
}
