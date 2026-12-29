// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"

	"volume-drivers.test/internal/common/image"
)

// These functions modify LUKS2 headers and update their checksums, so that we can create headers
// that cryptsetup itself wouldn't write.

func readHeader(path string, off int64) ([]byte, error) {
	start, err := image.ReadAt(path, off, 16)

	if err != nil {
		return nil, err
	}

	return image.ReadAt(path, off, int64(binary.BigEndian.Uint64(start[8:16])))
}

func writeHeader(path string, off int64, header []byte) error {
	checksum := header[448:512]

	clear(checksum)

	hash := sha256.Sum256(header)

	copy(checksum, hash[:])

	return image.WriteAt(path, off, header)
}

// ReadHeaderSize returns the size of the LUKS2 binary header plus its JSON area, which is also the
// offset of the secondary header.
func ReadHeaderSize(path string) (int64, error) {
	b, err := image.ReadAt(path, 0, 16)

	if err != nil {
		return 0, err
	}

	return int64(binary.BigEndian.Uint64(b[8:16])), nil
}

// RewriteJSON calls edit for the JSON metadata of both LUKS2 headers, and increases their sequence
// numbers.
func RewriteJSON(path string, edit func(md map[string]any)) error {
	return Rewrite(path, Rewriting{Edit: edit})
}

// Rewriting describes how Rewrite should change LUKS2 headers.
type Rewriting struct {
	Edit func(md map[string]any) // modifies the metadata
	// alternatively, the new contents of the JSON area, which don't have to be valid JSON
	Raw       []byte
	Secondary bool    // only change the secondary header, like an interrupted update
	SeqBump   uint64  // increase the sequence number by this (default 1)
	Label     *string // new label for the binary header
}

// Rewrite rewrites the JSON area of LUKS2 headers, and optionally the label, with correct
// checksums.
func Rewrite(path string, r Rewriting) error {
	size, err := ReadHeaderSize(path)

	if err != nil {
		return err
	}

	offsets := []int64{0, size}

	if r.Secondary {
		offsets = offsets[1:]
	}

	for _, off := range offsets {
		header, err := readHeader(path, off)

		if err != nil {
			return err
		}

		if err := r.apply(header); err != nil {
			return fmt.Errorf("%s: header at %d: %w", path, off, err)
		}

		if err := writeHeader(path, off, header); err != nil {
			return err
		}
	}

	return nil
}

func (r Rewriting) apply(header []byte) error {
	metadata := header[4096:]
	sequence, label := header[16:24], header[24:72]
	text := r.Raw

	if text == nil {
		edited, err := r.editMetadata(metadata)

		if err != nil {
			return err
		}

		text = edited
	}

	if len(text) >= len(metadata) {
		return errors.New("the new metadata is too big")
	}

	clear(metadata)
	copy(metadata, text)
	binary.BigEndian.PutUint64(sequence, binary.BigEndian.Uint64(sequence)+cmp.Or(r.SeqBump, 1))

	if r.Label != nil {
		clear(label)
		copy(label, *r.Label)
	}

	return nil
}

func (r Rewriting) editMetadata(area []byte) ([]byte, error) {
	var metadata map[string]any

	text, _, _ := bytes.Cut(area, []byte{0})

	if err := json.Unmarshal(text, &metadata); err != nil {
		return nil, err
	}

	if r.Edit != nil {
		r.Edit(metadata)
	}

	return json.Marshal(metadata)
}

// Corrupt overwrites n bytes at off with random bytes.
func Corrupt(path string, off int64, n int) error {
	noise := make([]byte, n)
	_, _ = rand.Read(noise)

	return image.WriteAt(path, off, noise)
}

// Wipe zeroes length bytes at off.
func Wipe(path string, off, length int64) error {
	return image.WriteAt(path, off, make([]byte, length))
}

// GetObject returns a JSON object in the metadata, for making changes to it.
func GetObject(metadata map[string]any, path ...string) map[string]any {
	object := metadata

	for _, name := range path {
		child, ok := object[name].(map[string]any)

		if !ok {
			child = map[string]any{}
			object[name] = child
		}

		object = child
	}

	return object
}
