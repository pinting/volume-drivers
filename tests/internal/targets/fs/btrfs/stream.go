// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"

	"volume-drivers.test/internal/common/image"
)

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
func crc32c(p []byte) uint32 {
	return ^crc32.Update(^uint32(0), castagnoli, p)
}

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

func (c *command) str(a int) string {
	return string(c.raw(a))
}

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

func (c *command) num(a int) uint64 {
	return binary.LittleEndian.Uint64(c.sized(a, 8))
}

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

// newNodes are the types that the commands make which need nothing else to be said.
var newNodes = map[int]byte{cMkfile: 'f', cMkdir: 'd', cMkfifo: 'p', cMksock: 's', cSymlink: 'l'}

// newNode makes what a command for a new file, directory, ... says.
func newNode(c *command) (*Node, error) {
	n := &Node{Type: newNodes[c.id], Mode: modeUnset, Xattrs: map[string]string{}}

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
			return nil, fmt.Errorf("mode %o", mode)
		}
	}

	return n, nil
}

// apply does what one command says.
func (r *Receiver) apply(s *Subvolume, c *command) error {
	path := c.str(aPath)

	switch c.id {
	case cMkfile, cMkdir, cMknod, cMkfifo, cMksock, cSymlink:
		n, err := newNode(c)

		if err != nil {
			return err
		}

		return s.add(path, n)
	case cRename:
		return s.rename(path, c.str(aPathTo))
	case cLink:
		n, err := s.find(c.str(aPathLink))

		if err != nil {
			return err
		}

		if n.Type == 'd' {
			return errors.New("a link to a directory")
		}

		return s.add(path, n)
	case cUnlink, cRmdir:
		return s.remove(path, c.id == cRmdir)
	}

	n, err := s.find(path)

	if err != nil {
		return err
	}

	switch c.id {
	case cWrite, cClone, cTruncate:
		return r.changeData(s, n, c)
	default:
		return n.changeMetadata(c)
	}
}

// changeData does what a command says to the contents of the file n of s.
func (r *Receiver) changeData(s *Subvolume, n *Node, c *command) error {
	if n.Type != 'f' {
		return errors.New("not a file")
	}

	switch c.id {
	case cTruncate:
		return n.resize(c.num(aSize))
	case cWrite:
		return n.write(c.num(aFileOffset), c.raw(aData))
	}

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
	have := uint64(len(f.data))
	toTheEnds := off+size == have && to+size >= uint64(len(n.data)) // (only then may the last block be a part of one)

	if off%cloneBlock != 0 || to%cloneBlock != 0 || size == 0 || off+size > have || size%cloneBlock != 0 && !toTheEnds {
		return fmt.Errorf("%d bytes from %d (of %d) to %d (of %d)", size, off, have, to, len(n.data))
	}

	return n.write(to, bytes.Clone(f.data[off:off+size]))
}

// changeMetadata does what a command says to anything but the contents of n.
func (n *Node) changeMetadata(c *command) error {
	switch c.id {
	case cSetXattr:
		if n.Xattrs == nil {
			n.Xattrs = map[string]string{}
		}

		n.Xattrs[c.str(aXattrName)] = c.str(aXattrData)
	case cRemoveXattr:
		if _, ok := n.Xattrs[c.str(aXattrName)]; !ok {
			return errors.New("no such xattr")
		}

		delete(n.Xattrs, c.str(aXattrName))
	case cChmod:
		if n.Type == 'l' {
			return errors.New("chmod would follow the symlink")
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
