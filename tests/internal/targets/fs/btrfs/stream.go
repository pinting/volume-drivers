// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"maps"
	"strings"

	"volume-drivers.test/internal/common/image"
)

// Node is a file, a directory, ... of a subvolume: as Linux's tools find it on the disk, or as a send stream makes it.
type Node struct {
	Type     byte // 'f', 'd', 'l' (symlink), 'c', 'b', 'p' (FIFO), 's' (socket)
	Mode     uint32
	UID, GID uint64
	Major    uint64
	Minor    uint64
	Mtime    string // seconds.nanoseconds; in a stream, "" until it's sent after the last change
	Size     int64
	Hash     string // of a file's content
	Target   string
	Xattrs   map[string]string
	Entries  map[string]*Node

	data []byte
}

// Subvolume is one with everything in it.
type Subvolume struct {
	Name     string
	UUID     string // hex; the received one, if it has been received
	CTransID uint64
	Root     *Node
}

func (s *Subvolume) key() string { return fmt.Sprintf("%s/%d", s.UUID, s.CTransID) }

// copy returns a snapshot. Files with several names stay one file.
func (s *Subvolume) copy() *Subvolume {
	seen := map[*Node]*Node{}
	var dup func(n *Node) *Node
	dup = func(n *Node) *Node {
		if seen[n] == nil {
			c := *n
			seen[n] = &c
			c.data, c.Xattrs = bytes.Clone(n.data), maps.Clone(n.Xattrs)
			if n.Entries != nil {
				c.Entries = map[string]*Node{}
				for name, e := range n.Entries {
					c.Entries[name] = dup(e)
				}
			}
		}
		return seen[n]
	}
	return &Subvolume{Root: dup(s.Root)}
}

// Compare says how got differs from want: names, which names are the same file, contents and metadata.
func (want *Subvolume) Compare(got *Subvolume) (problems []string) {
	say := func(path, format string, args ...any) {
		problems = append(problems, "/"+path+": "+fmt.Sprintf(format, args...))
	}
	pair, back := map[*Node]*Node{}, map[*Node]*Node{}
	var walk func(path string, w, g *Node)
	walk = func(path string, w, g *Node) {
		if pair[w] != nil || back[g] != nil {
			if pair[w] != g {
				say(path, "other names of the file are linked to it")
			}
			return
		}
		pair[w], back[g] = g, w
		if w.Type != g.Type {
			say(path, "type %c, should be %c", g.Type, w.Type)
			return
		}
		if w.Size != g.Size {
			say(path, "%d bytes, should be %d", g.Size, w.Size)
		} else if w.Hash != g.Hash {
			say(path, "the content differs")
		}
		if w.Target != g.Target {
			say(path, "leads to %q, should to %q", g.Target, w.Target)
		}
		if w.Major != g.Major || w.Minor != g.Minor {
			say(path, "device %d:%d, should be %d:%d", g.Major, g.Minor, w.Major, w.Minor)
		}
		if w.Mode != g.Mode && w.Type != 'l' { // (a symlink's can't be set)
			say(path, "mode %o, should be %o", g.Mode, w.Mode)
		}
		if w.UID != g.UID || w.GID != g.GID {
			say(path, "owner %d:%d, should be %d:%d", g.UID, g.GID, w.UID, w.GID)
		}
		if w.Mtime != g.Mtime {
			say(path, "mtime %q, should be %q", g.Mtime, w.Mtime)
		}
		for n, v := range w.Xattrs {
			if x, ok := g.Xattrs[n]; !ok {
				say(path, "no xattr %q", n)
			} else if x != v {
				say(path, "xattr %q is %q, should be %q", n, x, v)
			}
		}
		for n := range g.Xattrs {
			if _, ok := w.Xattrs[n]; !ok {
				say(path, "unexpected xattr %q", n)
			}
		}
		for n, e := range w.Entries {
			if g.Entries[n] == nil {
				say(path, "no %q", n)
			} else {
				walk(strings.TrimPrefix(path+"/"+n, "/"), e, g.Entries[n])
			}
		}
		for n := range g.Entries {
			if w.Entries[n] == nil {
				say(path, "unexpected: %q", n)
			}
		}
	}
	walk("", want.Root, got.Root)
	return
}

// The commands and attributes of a stream, version 1 (btrfs-progs' kernel-shared/send.h names them alike).
const (
	cSubvol = iota + 1
	cSnapshot
	cMkfile
	cMkdir
	cMknod
	cMkfifo
	cMksock
	cSymlink
	cRename
	cLink
	cUnlink
	cRmdir
	cSetXattr
	cRemoveXattr
	cWrite
	cClone
	cTruncate
	cChmod
	cChown
	cUtimes
	cEnd
)

const (
	aUUID          = 1
	aCTransID      = 2
	aIno           = 3
	aSize          = 4
	aMode          = 5
	aUID           = 6
	aGID           = 7
	aRdev          = 8
	aCtime         = 9
	aMtime         = 10
	aAtime         = 11
	aXattrName     = 13
	aXattrData     = 14
	aPath          = 15
	aPathTo        = 16
	aPathLink      = 17
	aFileOffset    = 18
	aData          = 19
	aCloneUUID     = 20
	aCloneCTransID = 21
	aClonePath     = 22
	aCloneOffset   = 23
	aCloneLen      = 24
)

const (
	streamMagic = "btrfs-stream\x00\x01\x00\x00\x00"
	maxCommand  = 64 << 10 // the buffer of btrfs receive
	cloneBlock  = 4096
	modeUnset   = 1 << 16 // what the receiver makes has no mode before it's sent one
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// crc32c is Btrfs' way: from 0, and not inverted.
func crc32c(p []byte) uint32 { return ^crc32.Update(^uint32(0), castagnoli, p) }

// Receiver does what btrfs receive would do with send streams, in memory (there's no Btrfs to receive into without a
// Linux machine), and is stricter: an error is anything that a correct stream has no reason to do, even if Linux
// would let it pass.
type Receiver struct {
	received map[string]*Subvolume // by UUID and transaction
}

// Commands is how many commands of each kind a stream had.
type Commands map[string]int

var commandNames = [...]string{cSubvol: "subvol", cSnapshot: "snapshot", cMkfile: "mkfile", cMkdir: "mkdir", cMknod: "mknod",
	cMkfifo: "mkfifo", cMksock: "mksock", cSymlink: "symlink", cRename: "rename", cLink: "link", cUnlink: "unlink",
	cRmdir: "rmdir", cSetXattr: "set_xattr", cRemoveXattr: "remove_xattr", cWrite: "write", cClone: "clone",
	cTruncate: "truncate", cChmod: "chmod", cChown: "chown", cUtimes: "utimes", cEnd: "end"}

type command struct {
	id    int
	attrs map[int][]byte
	err   error // the first attribute missing or of the wrong size
}

func (c *command) raw(a int) []byte {
	v, ok := c.attrs[a]
	if !ok && c.err == nil {
		c.err = fmt.Errorf("no attribute %d", a)
	}
	return v
}

func (c *command) str(a int) string { return string(c.raw(a)) }

func (c *command) sized(a, n int) []byte {
	v := c.raw(a)
	if len(v) != n {
		if c.err == nil {
			c.err = fmt.Errorf("attribute %d has %d bytes, not %d", a, len(v), n)
		}
		return make([]byte, n)
	}
	return v
}

func (c *command) num(a int) uint64 { return binary.LittleEndian.Uint64(c.sized(a, 8)) }

func (c *command) String() string {
	s := commandNames[c.id]
	for _, a := range []int{aPath, aPathTo, aPathLink, aClonePath, aXattrName} {
		if v, ok := c.attrs[a]; ok {
			s += fmt.Sprintf(" %q", v)
		}
	}
	return s
}

// Receive applies a stream to a copy of its parent, one of those received before, and returns the result.
func (r *Receiver) Receive(stream []byte) (*Subvolume, Commands, error) {
	var s *Subvolume
	count := Commands{}
	rest, ok := bytes.CutPrefix(stream, []byte(streamMagic))
	if !ok {
		return nil, count, fmt.Errorf("not a send stream of version 1")
	}
	for n := 0; ; n++ {
		at := len(stream) - len(rest)
		c, left, err := nextCommand(rest)
		if err != nil {
			return nil, count, fmt.Errorf("command %d, at byte %d: %w", n, at, err)
		}
		rest = left
		count[commandNames[c.id]]++
		if c.id == cEnd {
			break
		}
		if (c.id == cSubvol || c.id == cSnapshot) != (n == 0) {
			return nil, count, fmt.Errorf("command %d is %s", n, c)
		}
		if n == 0 {
			s, err = r.start(c)
		} else {
			err = r.apply(s, c)
		}
		if err == nil {
			err = c.err
		}
		if err != nil {
			return nil, count, fmt.Errorf("command %d, at byte %d: %s: %w", n, at, c, err)
		}
	}
	if s == nil || len(rest) > 0 {
		return nil, count, fmt.Errorf("the stream has no subvolume, or %d bytes after its end", len(rest))
	}
	var hash func(n *Node)
	hash = func(n *Node) {
		if n.Type == 'f' {
			n.Size, n.Hash = int64(len(n.data)), image.BytesSHA256(n.data)
		}
		for _, e := range n.Entries {
			hash(e)
		}
	}
	hash(s.Root)
	if r.received == nil {
		r.received = map[string]*Subvolume{}
	}
	r.received[s.key()] = s
	return s, count, nil
}

func nextCommand(b []byte) (*command, []byte, error) {
	if len(b) < 10 {
		return nil, nil, fmt.Errorf("the stream ends without an end command")
	}
	size := uint64(binary.LittleEndian.Uint32(b)) + 10
	c := &command{id: int(binary.LittleEndian.Uint16(b[4:])), attrs: map[int][]byte{}}
	if size >= maxCommand || size > uint64(len(b)) {
		return nil, nil, fmt.Errorf("command of %d bytes, with %d left", size, len(b))
	}
	if c.id < cSubvol || c.id > cEnd {
		return nil, nil, fmt.Errorf("unknown command %d", c.id)
	}
	whole := bytes.Clone(b[:size])
	clear(whole[6:10])
	if sum := binary.LittleEndian.Uint32(b[6:]); sum != crc32c(whole) {
		return nil, nil, fmt.Errorf("checksum %08x, should be %08x", sum, crc32c(whole))
	}
	for p := whole[10:]; len(p) > 0; {
		if len(p) < 4 || len(p)-4 < int(binary.LittleEndian.Uint16(p[2:])) {
			return nil, nil, fmt.Errorf("%s: an attribute goes beyond its end", c)
		}
		a, n := int(binary.LittleEndian.Uint16(p)), int(binary.LittleEndian.Uint16(p[2:]))
		if _, twice := c.attrs[a]; twice {
			return nil, nil, fmt.Errorf("%s: attribute %d twice", c, a)
		}
		c.attrs[a], p = p[4:4+n], p[4+n:]
	}
	return c, b[size:], nil
}

func (r *Receiver) start(c *command) (*Subvolume, error) {
	s := &Subvolume{Root: &Node{Type: 'd', Mode: modeUnset, Entries: map[string]*Node{}}}
	if c.id == cSnapshot {
		parent := Subvolume{UUID: hex.EncodeToString(c.sized(aCloneUUID, 16)), CTransID: c.num(aCloneCTransID)}
		p := r.received[parent.key()]
		if p == nil {
			return nil, fmt.Errorf("the parent %s hasn't been received", parent.key())
		}
		s = p.copy()
	}
	s.Name, s.UUID, s.CTransID = c.str(aPath), hex.EncodeToString(c.sized(aUUID, 16)), c.num(aCTransID)
	return s, nil
}

// find returns what's at a path, which may not lead through a symlink.
func (s *Subvolume) find(path string) (*Node, error) {
	n := s.Root
	if path == "" {
		return n, nil
	}
	for _, name := range strings.Split(path, "/") {
		if n = n.Entries[name]; n == nil {
			return nil, fmt.Errorf("%q doesn't exist (no %q)", path, name)
		}
	}
	return n, nil
}

func (s *Subvolume) parent(path string) (*Node, string, error) {
	dir, name := "", path
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		dir, name = path[:i], path[i+1:]
	}
	if name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsRune(name, 0) {
		return nil, "", fmt.Errorf("%q isn't a name", path)
	}
	d, err := s.find(dir)
	if err == nil && d.Type != 'd' {
		err = fmt.Errorf("%q isn't a directory", dir)
	}
	return d, name, err
}

func (s *Subvolume) add(path string, n *Node) error {
	d, name, err := s.parent(path)
	if err != nil {
		return err
	}
	if d.Entries[name] != nil {
		return fmt.Errorf("%q exists", path)
	}
	d.Entries[name], d.Mtime = n, ""
	return nil
}

func (s *Subvolume) remove(path string, dir bool) error {
	d, name, err := s.parent(path)
	if err != nil {
		return err
	}
	n := d.Entries[name]
	if n == nil || (n.Type == 'd') != dir || len(n.Entries) > 0 {
		return fmt.Errorf("%q doesn't exist, is of the wrong type or isn't empty", path)
	}
	delete(d.Entries, name)
	d.Mtime = ""
	return nil
}

func (n *Node) contains(x *Node) bool {
	if n == x {
		return true
	}
	for _, e := range n.Entries {
		if e.contains(x) {
			return true
		}
	}
	return false
}

func (r *Receiver) apply(s *Subvolume, c *command) error {
	path := c.str(aPath)
	switch c.id {
	case cMkfile, cMkdir, cMknod, cMkfifo, cMksock, cSymlink:
		n := &Node{Type: map[int]byte{cMkfile: 'f', cMkdir: 'd', cMkfifo: 'p', cMksock: 's', cSymlink: 'l'}[c.id], Mode: modeUnset, Xattrs: map[string]string{}}
		c.num(aIno) // (Linux insists on it)
		switch c.id {
		case cMkdir:
			n.Entries = map[string]*Node{}
		case cSymlink:
			n.Target = c.str(aPathLink)
			n.Size = int64(len(n.Target))
		case cMknod:
			dev := c.num(aRdev) // as mknod(2) takes it
			n.Major, n.Minor = dev>>8&0xFFF|dev>>32&^0xFFF, dev&0xFF|dev>>12&0xFFFFFF00
			switch mode := c.num(aMode) & 0o170000; mode {
			case 0o020000:
				n.Type = 'c'
			case 0o060000:
				n.Type = 'b'
			default:
				return fmt.Errorf("mode %o", mode)
			}
		}
		return s.add(path, n)
	case cRename:
		to := c.str(aPathTo)
		n, err := s.find(path)
		if err != nil {
			return err
		}
		d, _, err := s.parent(to)
		if err != nil {
			return err
		}
		if n.contains(d) {
			return fmt.Errorf("into itself")
		}
		if err := s.add(to, n); err != nil {
			return err
		}
		d, name, err := s.parent(path)
		if err == nil {
			delete(d.Entries, name)
			d.Mtime = ""
		}
		return err
	case cLink:
		n, err := s.find(c.str(aPathLink))
		if err != nil {
			return err
		}
		if n.Type == 'd' {
			return fmt.Errorf("a link to a directory")
		}
		return s.add(path, n)
	case cUnlink, cRmdir:
		return s.remove(path, c.id == cRmdir)
	}

	n, err := s.find(path)
	if err != nil {
		return err
	}
	if (c.id == cWrite || c.id == cClone || c.id == cTruncate) && n.Type != 'f' {
		return fmt.Errorf("not a file")
	}
	put := func(off uint64, data []byte) error {
		end := off + uint64(len(data))
		if end > 1<<30 {
			return fmt.Errorf("data at %d", off)
		}
		if end > uint64(len(n.data)) {
			n.data = append(n.data, make([]byte, end-uint64(len(n.data)))...)
		}
		copy(n.data[off:], data)
		n.Mtime = ""
		return nil
	}
	switch c.id {
	case cSetXattr:
		if n.Xattrs == nil {
			n.Xattrs = map[string]string{}
		}
		n.Xattrs[c.str(aXattrName)] = c.str(aXattrData)
	case cRemoveXattr:
		if _, ok := n.Xattrs[c.str(aXattrName)]; !ok {
			return fmt.Errorf("no such xattr")
		}
		delete(n.Xattrs, c.str(aXattrName))
	case cWrite:
		return put(c.num(aFileOffset), c.raw(aData))
	case cClone:
		from := Subvolume{UUID: hex.EncodeToString(c.sized(aCloneUUID, 16)), CTransID: c.num(aCloneCTransID)}
		src := s
		if from.key() != s.key() {
			if src = r.received[from.key()]; src == nil {
				return fmt.Errorf("from %s, which hasn't been received", from.key())
			}
		}
		f, err := src.find(c.str(aClonePath))
		if err != nil {
			return fmt.Errorf("the source: %w", err)
		}
		off, size, to := c.num(aCloneOffset), c.num(aCloneLen), c.num(aFileOffset)
		if off%cloneBlock != 0 || to%cloneBlock != 0 || size == 0 || off+size > uint64(len(f.data)) ||
			size%cloneBlock != 0 && (off+size != uint64(len(f.data)) || to+size < uint64(len(n.data))) {
			return fmt.Errorf("%d bytes from %d (of %d) to %d (of %d)", size, off, len(f.data), to, len(n.data))
		}
		return put(to, bytes.Clone(f.data[off:off+size]))
	case cTruncate:
		size := c.num(aSize)
		if size > 1<<30 {
			return fmt.Errorf("to %d bytes", size)
		}
		if size < uint64(len(n.data)) {
			n.data = n.data[:size:size]
		} else {
			n.data = append(n.data, make([]byte, size-uint64(len(n.data)))...)
		}
		n.Mtime = ""
	case cChmod:
		if n.Type == 'l' {
			return fmt.Errorf("chmod would follow the symlink")
		}
		n.Mode = uint32(c.num(aMode)) & 0o7777
	case cChown:
		n.UID, n.GID = c.num(aUID), c.num(aGID)
		if n.Type == 'f' && n.Mode != modeUnset {
			n.Mode &^= 0o6000
		}
	case cUtimes:
		c.sized(aAtime, 12)
		c.sized(aCtime, 12)
		t := c.sized(aMtime, 12)
		n.Mtime = fmt.Sprintf("%d.%d", binary.LittleEndian.Uint64(t), binary.LittleEndian.Uint32(t[8:]))
	}
	return nil
}
