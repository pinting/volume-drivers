// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
)

// plainNodes maps the commands that don't need any other information to the type of node that they
// create.
var plainNodes = map[int]byte{cmdMkfile: 'f', cmdMkdir: 'd', cmdMkfifo: 'p', cmdMksock: 's', cmdSymlink: 'l'}

// Receiver does the same as btrfs receive but in memory, as we don't have a Linux machine with a
// Btrfs volume to receive into. It's also stricter. It returns an error for anything that a correct
// stream has no reason to do, even if Linux would accept it.
type Receiver struct {
	received map[string]*Subvolume // by UUID and transaction
}

// Receive applies a stream to a copy of its parent, which must have been received before, and
// returns the result.
func (r *Receiver) Receive(stream []byte) (*Subvolume, Commands, error) {
	count := Commands{}
	rest, ok := bytes.CutPrefix(stream, []byte(streamMagic))

	if !ok {
		return nil, count, errors.New("not a send stream of version 1")
	}

	var subvolume *Subvolume

	for n := 0; ; n++ {
		at := len(stream) - len(rest)
		c, left, err := parseCommand(rest)

		if err != nil {
			return nil, count, fmt.Errorf("command %d, at byte %d: %w", n, at, err)
		}

		rest = left
		count[commandNames[c.id]]++

		if c.id == cmdEnd {
			break
		}

		subvolume, err = r.execute(subvolume, c)

		if err != nil {
			return nil, count, fmt.Errorf("command %d, at byte %d: %s: %w", n, at, c, err)
		}
	}

	if subvolume == nil || len(rest) > 0 {
		return nil, count, fmt.Errorf("the stream has no subvolume, or %d bytes after its end", len(rest))
	}

	subvolume.Root.hash()

	if r.received == nil {
		r.received = map[string]*Subvolume{}
	}

	r.received[subvolume.getKey()] = subvolume

	return subvolume, count, nil
}

// execute executes a command for a subvolume and returns it. The subvolume is nil for the first
// command of the stream.
func (r *Receiver) execute(s *Subvolume, c *command) (*Subvolume, error) {
	var err error

	if s == nil {
		s, err = r.start(c)
	} else {
		err = r.apply(s, c)
	}

	return s, cmp.Or(err, c.err)
}

// start creates the subvolume given by the first command of a stream.
func (r *Receiver) start(c *command) (*Subvolume, error) {
	var subvolume *Subvolume

	switch c.id {
	case cmdSubvol:
		subvolume = &Subvolume{Root: &Node{Type: 'd', Mode: modeUnset, Entries: map[string]*Node{}}}
	case cmdSnapshot:
		parent := r.received[c.getSource()]

		if parent == nil {
			return nil, fmt.Errorf("the parent %s hasn't been received", c.getSource())
		}

		subvolume = parent.snapshot()
	default:
		return nil, errors.New("a stream must start with a subvolume")
	}

	subvolume.Name = c.getString(attrPath)
	subvolume.UUID = hex.EncodeToString(c.getSized(attrUUID, 16))
	subvolume.CTransID = c.getNumber(attrCTransID)

	return subvolume, nil
}

// apply executes a single command.
func (r *Receiver) apply(s *Subvolume, c *command) error {
	path := c.getString(attrPath)

	switch c.id {
	case cmdSubvol, cmdSnapshot:
		return errors.New("only a stream's first command may be one")
	case cmdMkfile, cmdMkdir, cmdMknod, cmdMkfifo, cmdMksock, cmdSymlink:
		return createNode(s, path, c)
	case cmdRename:
		return s.rename(path, c.getString(attrPathTo))
	case cmdLink:
		return linkNode(s, path, c)
	case cmdUnlink, cmdRmdir:
		return s.remove(path, c.id == cmdRmdir)
	}

	node, err := s.find(path)

	if err != nil {
		return err
	}

	switch c.id {
	case cmdWrite, cmdClone, cmdTruncate:
		return r.changeData(s, node, c)
	default:
		return node.changeMetadata(c)
	}
}

// createNode creates the file, directory etc. described by a command.
func createNode(s *Subvolume, path string, c *command) error {
	node := &Node{
		Type:   plainNodes[c.id],
		Mode:   modeUnset,
		Xattrs: map[string]string{},
	}

	c.getNumber(attrIno) // required by Linux

	switch c.id {
	case cmdMkdir:
		node.Entries = map[string]*Node{}
	case cmdSymlink:
		node.Target = c.getString(attrPathLink)
		node.Size = int64(len(node.Target))
	case cmdMknod:
		if err := node.setDevice(c.getNumber(attrMode), c.getNumber(attrRdev)); err != nil {
			return err
		}
	}

	return s.add(path, node)
}

// setDevice sets the mode and device number, in the format used by mknod(2).
func (n *Node) setDevice(mode, device uint64) error {
	switch kind := mode & 0o170000; kind {
	case 0o020000:
		n.Type = 'c'
	case 0o060000:
		n.Type = 'b'
	default:
		return fmt.Errorf("mode %o", kind)
	}

	n.Major = device>>8&0xFFF | device>>32&^0xFFF
	n.Minor = device&0xFF | device>>12&0xFFFFFF00

	return nil
}

func linkNode(s *Subvolume, path string, c *command) error {
	node, err := s.find(c.getString(attrPathLink))

	if err != nil {
		return err
	}

	if node.Type == 'd' {
		return errors.New("a link to a directory")
	}

	return s.add(path, node)
}

// changeData executes a command that changes the contents of a file.
func (r *Receiver) changeData(s *Subvolume, file *Node, c *command) error {
	if file.Type != 'f' {
		return errors.New("not a file")
	}

	switch c.id {
	case cmdTruncate:
		return file.resize(c.getNumber(attrSize))
	case cmdWrite:
		return file.write(c.getNumber(attrFileOffset), c.getBytes(attrData))
	default:
		return r.clone(s, file, c)
	}
}

// clone makes a file share the data of another one, which can be in a subvolume that was received
// earlier.
func (r *Receiver) clone(s *Subvolume, file *Node, c *command) error {
	from := s

	if key := c.getSource(); key != s.getKey() {
		from = r.received[key]

		if from == nil {
			return fmt.Errorf("from %s, which hasn't been received", key)
		}
	}

	source, err := from.find(c.getString(attrClonePath))

	if err != nil {
		return fmt.Errorf("the source: %w", err)
	}

	off, size, to := c.getNumber(attrCloneOffset), c.getNumber(attrCloneLen), c.getNumber(attrFileOffset)
	have := uint64(len(source.data))
	// only in this case can the last block be a partial one
	toTheEnds := off+size == have && to+size >= uint64(len(file.data))
	aligned := off%cloneBlock == 0 && to%cloneBlock == 0 && (size%cloneBlock == 0 || toTheEnds)

	if !aligned || size == 0 || off+size > have {
		return fmt.Errorf("%d bytes from %d (of %d) to %d (of %d)", size, off, have, to, len(file.data))
	}

	return file.write(to, bytes.Clone(source.data[off:off+size]))
}

// changeMetadata executes a command that changes anything other than the contents.
func (n *Node) changeMetadata(c *command) error {
	switch c.id {
	case cmdSetXattr:
		if n.Xattrs == nil {
			n.Xattrs = map[string]string{}
		}

		n.Xattrs[c.getString(attrXattrName)] = c.getString(attrXattrData)
	case cmdRemoveXattr:
		name := c.getString(attrXattrName)

		if _, ok := n.Xattrs[name]; !ok {
			return errors.New("no such xattr")
		}

		delete(n.Xattrs, name)
	case cmdChmod:
		if n.Type == 'l' {
			return errors.New("chmod would follow the symlink")
		}

		n.Mode = uint32(c.getNumber(attrMode)) & 0o7777
	case cmdChown:
		n.UID = c.getNumber(attrUID)
		n.GID = c.getNumber(attrGID)

		if n.Type == 'f' && n.Mode != modeUnset {
			n.Mode &^= 0o6000
		}
	case cmdUtimes:
		c.getSized(attrAtime, 12)
		c.getSized(attrCtime, 12)

		mtime := c.getSized(attrMtime, 12)
		n.Mtime = fmt.Sprintf("%d.%d", le.Uint64(mtime), le.Uint32(mtime[8:]))
	}

	return nil
}
