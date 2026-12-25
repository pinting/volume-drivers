// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"bytes"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// Push copies host files into a guest directory, checking their hashes there.
func (g *Guest) Push(dest string, paths ...string) error {
	for _, p := range paths {
		if err := g.m.agent().PutFile(p, dest+`\`+filepath.Base(p)); err != nil {
			return err
		}
	}

	return nil
}

// PushTree replaces a guest directory with a copy of a host directory tree.
func (g *Guest) PushTree(root, dest string) error {
	return g.m.agent().PutTree(root, dest)
}

// Fetch reads a guest file.
func (g *Guest) Fetch(path string) ([]byte, error) {
	var b bytes.Buffer
	err := g.m.agent().GetFile(path, &b)

	return b.Bytes(), err
}

// ReadText returns a guest text file's content ("" if there is none, or it can't be read).
func (g *Guest) ReadText(path string) string {
	b, err := g.Fetch(path)

	if err != nil {
		return ""
	}

	return decodeText(b)
}

// decodeText turns the bytes of a text file into a string: UTF-16 with a byte order mark, as PowerShell's
// redirections write it, or UTF-8.
func decodeText(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}):
		u := make([]uint16, (len(b)-2)/2)

		for i := range u {
			u[i] = uint16(b[2+2*i]) | uint16(b[3+2*i])<<8
		}

		return string(utf16.Decode(u))
	case bytes.HasPrefix(b, []byte{0xef, 0xbb, 0xbf}):
		b = b[3:]
	}

	return strings.ToValidUTF8(string(b), "�")
}
