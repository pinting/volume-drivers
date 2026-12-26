// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"volume-drivers.test/internal/common/hostexec"
)

const pieceSize = 16

var keyDump = regexp.MustCompile(`(?:MK|Volume key) dump:\s*((?:[0-9a-f]{2}\s+)+)`)

// DumpVolumeKey returns the container's volume key as cryptsetup recovers it with a passphrase
// (header: a detached header, or "").
func DumpVolumeKey(path string, pass []byte, header string) ([]byte, error) {
	args := []string{"cryptsetup", "luksDump", "--dump-volume-key", "--batch-mode", "--key-file", "-"}

	if header != "" {
		args = append(args, "--header", header)
	}

	r, err := hostexec.Must(pass, append(args, path)...)

	if err != nil {
		return nil, err
	}

	found := keyDump.FindStringSubmatch(r.Output() + "\n")

	if found == nil {
		return nil, fmt.Errorf("no volume key in cryptsetup's output:\n%s", r.Output())
	}

	return hex.DecodeString(strings.Join(strings.Fields(found[1]), ""))
}

// KeyFind is where a 16-byte piece of a key was found in a memory dump.
type KeyFind struct {
	Piece  int
	Offset int64
}

// FindKeys searches a memory dump for the 16-byte pieces of each key (an AES key schedule
// starts with the key itself, so schedules are found too). It returns the finds per key name
// and hex dumps around the first few. The dump may be a stream (a guest's memory straight from QEMU, through a pipe: an
// 8 GiB guest's memory needn't be in a file); it is read to its end.
func FindKeys(dump io.Reader, keys map[string][]byte) (map[string][]KeyFind, []string, error) {
	const chunk = 64 << 20
	const keep = 1024 // kept from the chunk before: a piece across the boundary, and context

	search := &keySearch{keys: keys, found: map[string][]KeyFind{}}
	buffer := make([]byte, keep+chunk)
	have := 0

	for {
		n, err := io.ReadFull(dump, buffer[have:])
		have += n

		search.scan(buffer[:have])

		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return search.found, search.context, nil
		}

		if err != nil {
			return nil, nil, err
		}

		copy(buffer, buffer[have-keep:have])

		search.base += int64(have - keep)
		search.searched = keep - pieceSize + 1
		have = keep
	}
}

type keySearch struct {
	keys     map[string][]byte
	found    map[string][]KeyFind
	context  []string
	base     int64 // the dump's offset of the data that is scanned
	searched int   // pieces that start in this part of it have been searched for last time
}

func (s *keySearch) scan(data []byte) {
	for name, key := range s.keys {
		for piece := range len(key) / pieceSize {
			s.scanPiece(data, name, piece)
		}
	}
}

func (s *keySearch) scanPiece(data []byte, name string, piece int) {
	wanted := s.keys[name][piece*pieceSize : (piece+1)*pieceSize]
	from := s.searched

	for len(s.found[name]) < 16 {
		i := bytes.Index(data[from:], wanted)

		if i < 0 {
			return
		}

		at := from + i
		from = at + 1
		s.found[name] = append(s.found[name], KeyFind{Piece: piece, Offset: s.base + int64(at)})

		if len(s.context) < 8 {
			title := fmt.Sprintf("%s piece %d at %#x:\n", name, piece, s.base+int64(at))
			s.context = append(s.context, title+s.dumpAround(data, at)+describeTrapFrame(data, at))
		}
	}
}

func (s *keySearch) dumpAround(data []byte, at int) string {
	var rows []string

	first := max(0, at&^15-96)

	for row := first; row < first+224 && row+16 <= len(data); row += 16 {
		rows = append(rows, fmt.Sprintf("  %#012x: % x", s.base+int64(row), data[row:row+16]))
	}

	return strings.Join(rows, "\n")
}

// The parts of a KTRAP_FRAME, in which Windows saves the registers of what an interrupt has stopped.
const (
	trapMXCSR = 0x2c
	trapXMM0  = 0x70
	trapRIP   = 0x168
	trapCS    = 0x170
	trapRSP   = 0x180
	trapSize  = 0x190
	savedXMMs = 6
	usualCSR  = 0x1f80 // what Windows runs with
)

// describeTrapFrame says which register a find is, if it is where a trap frame of the kernel's would have it: the frame's
// MXCSR fits. The other registers are right only if nothing has used that part of the stack since (cs has to be 0x10).
func describeTrapFrame(data []byte, at int) string {
	for register := range savedXMMs {
		frame := at - trapXMM0 - 16*register

		if frame < 0 || frame+trapSize > len(data) || binary.LittleEndian.Uint32(data[frame+trapMXCSR:]) != usualCSR {
			continue
		}

		read := func(offset int) uint64 { return binary.LittleEndian.Uint64(data[frame+offset:]) }

		return fmt.Sprintf("\n  XMM%d of what looks like a trap frame: rip %#x, cs %#x, rsp %#x", register, read(trapRIP), read(trapCS), read(trapRSP))
	}

	return ""
}
