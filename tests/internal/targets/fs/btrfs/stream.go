// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
)

// Commands and attributes in version 1 of the stream format, using the same names as
// kernel-shared/send.h in btrfs-progs.
const (
	cmdSubvol = iota + 1
	cmdSnapshot
	cmdMkfile
	cmdMkdir
	cmdMknod
	cmdMkfifo
	cmdMksock
	cmdSymlink
	cmdRename
	cmdLink
	cmdUnlink
	cmdRmdir
	cmdSetXattr
	cmdRemoveXattr
	cmdWrite
	cmdClone
	cmdTruncate
	cmdChmod
	cmdChown
	cmdUtimes
	cmdEnd
)

const (
	attrUUID          = 1
	attrCTransID      = 2
	attrIno           = 3
	attrSize          = 4
	attrMode          = 5
	attrUID           = 6
	attrGID           = 7
	attrRdev          = 8
	attrCtime         = 9
	attrMtime         = 10
	attrAtime         = 11
	attrXattrName     = 13
	attrXattrData     = 14
	attrPath          = 15
	attrPathTo        = 16
	attrPathLink      = 17
	attrFileOffset    = 18
	attrData          = 19
	attrCloneUUID     = 20
	attrCloneCTransID = 21
	attrClonePath     = 22
	attrCloneOffset   = 23
	attrCloneLen      = 24
)

const (
	streamMagic = "btrfs-stream\x00\x01\x00\x00\x00"
	maxCommand  = 64 << 10 // size of the buffer in btrfs receive
	cloneBlock  = 4096
	modeUnset   = 1 << 16 // new files don't have a mode until one has been sent
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// crc32c is the variant used by Btrfs, which starts at 0 and doesn't invert the result.
func crc32c(p []byte) uint32 {
	return ^crc32.Update(^uint32(0), castagnoli, p)
}

// Commands contains the number of commands of each type in a stream.
type Commands map[string]int

var commandNames = [...]string{
	cmdSubvol:      "subvol",
	cmdSnapshot:    "snapshot",
	cmdMkfile:      "mkfile",
	cmdMkdir:       "mkdir",
	cmdMknod:       "mknod",
	cmdMkfifo:      "mkfifo",
	cmdMksock:      "mksock",
	cmdSymlink:     "symlink",
	cmdRename:      "rename",
	cmdLink:        "link",
	cmdUnlink:      "unlink",
	cmdRmdir:       "rmdir",
	cmdSetXattr:    "set_xattr",
	cmdRemoveXattr: "remove_xattr",
	cmdWrite:       "write",
	cmdClone:       "clone",
	cmdTruncate:    "truncate",
	cmdChmod:       "chmod",
	cmdChown:       "chown",
	cmdUtimes:      "utimes",
	cmdEnd:         "end",
}

// command is a command in a stream with its attributes.
type command struct {
	id    int
	attrs map[int][]byte
	err   error // set to the first attribute that's missing or has the wrong size
}

// parseCommand parses the command at the start of a stream, and also returns the rest of the
// stream.
func parseCommand(stream []byte) (*command, []byte, error) {
	if len(stream) < 10 {
		return nil, nil, errors.New("the stream ends without an end command")
	}

	size := uint64(le.Uint32(stream)) + 10
	c := &command{id: int(le.Uint16(stream[4:])), attrs: map[int][]byte{}}

	if size >= maxCommand || size > uint64(len(stream)) {
		return nil, nil, fmt.Errorf("command of %d bytes, with %d left", size, len(stream))
	}

	if c.id < cmdSubvol || c.id > cmdEnd {
		return nil, nil, fmt.Errorf("unknown command %d", c.id)
	}

	whole := bytes.Clone(stream[:size])

	clear(whole[6:10]) // the field for the checksum itself

	if sum := le.Uint32(stream[6:]); sum != crc32c(whole) {
		return nil, nil, fmt.Errorf("checksum %08x, should be %08x", sum, crc32c(whole))
	}

	if err := c.parseAttributes(whole[10:]); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", c, err)
	}

	return c, stream[size:], nil
}

func (c *command) parseAttributes(data []byte) error {
	for len(data) > 0 {
		if len(data) < 4 || len(data)-4 < int(le.Uint16(data[2:])) {
			return errors.New("an attribute goes beyond its end")
		}

		id, end := int(le.Uint16(data)), 4+int(le.Uint16(data[2:]))

		if _, twice := c.attrs[id]; twice {
			return fmt.Errorf("attribute %d twice", id)
		}

		c.attrs[id] = data[4:end]
		data = data[end:]
	}

	return nil
}

func (c *command) getBytes(id int) []byte {
	value, ok := c.attrs[id]

	if !ok && c.err == nil {
		c.err = fmt.Errorf("no attribute %d", id)
	}

	return value
}

func (c *command) getString(id int) string {
	return string(c.getBytes(id))
}

func (c *command) getSized(id, size int) []byte {
	value := c.getBytes(id)

	if len(value) == size {
		return value
	}

	if c.err == nil {
		c.err = fmt.Errorf("attribute %d has %d bytes, not %d", id, len(value), size)
	}

	return make([]byte, size)
}

func (c *command) getNumber(id int) uint64 {
	return le.Uint64(c.getSized(id, 8))
}

// getSource returns the key of the subvolume that's the source of a clone or snapshot.
func (c *command) getSource() string {
	source := Subvolume{
		UUID:     hex.EncodeToString(c.getSized(attrCloneUUID, 16)),
		CTransID: c.getNumber(attrCloneCTransID),
	}

	return source.getKey()
}

func (c *command) String() string {
	text := commandNames[c.id]

	for _, id := range []int{attrPath, attrPathTo, attrPathLink, attrClonePath, attrXattrName} {
		if value, ok := c.attrs[id]; ok {
			text += fmt.Sprintf(" %q", value)
		}
	}

	return text
}
