// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"time"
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

// HashFile hashes a guest file (opened sharing everything, so files in use can be hashed).
func (g *Guest) HashFile(path string) (string, error) {
	r, err := g.RunPS(fmt.Sprintf("$f = [IO.File]::Open(%s, 'Open', 'Read', 'ReadWrite, Delete')\n", Quote(path))+
		"try { $h = [Security.Cryptography.SHA256]::Create().ComputeHash($f); -join ($h | ForEach-Object { $_.ToString('x2') }) }"+
		" finally { $f.Close() }", 10*time.Minute)

	if err != nil {
		return "", err
	}

	if r.Code != 0 {
		return "", fmt.Errorf("hashing %s failed: %s", path, r.Stderr)
	}

	return strings.TrimSpace(r.Stdout), nil
}

const hashTreeScript = `$root = (Resolve-Path -LiteralPath %s).ProviderPath.TrimEnd('\')
Get-ChildItem -LiteralPath $root -Recurse -File -Force |
    Where-Object { $_.FullName -notlike '*System Volume Information*' -and $_.FullName -notlike '*$RECYCLE.BIN*' } |
    ForEach-Object {
        $hash = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash
        $path = $_.FullName.Substring($root.Length + 1).Replace('\', '/')
        "H $hash " + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($path))
    }`

// HashTree hashes every file under a guest directory: relative slash path -> sha256.
func (g *Guest) HashTree(root string) (map[string]string, error) {
	r, err := g.RunPS(fmt.Sprintf(hashTreeScript, Quote(root)), time.Hour)

	if err != nil {
		return nil, err
	}

	hashes := parseHashes(r.Stdout)

	if r.Code != 0 {
		return hashes, fmt.Errorf("hashing %s failed: %s", root, r.Stderr)
	}

	return hashes, nil
}

func parseHashes(out string) map[string]string {
	hashes := map[string]string{}

	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)

		if len(fields) != 3 || fields[0] != "H" {
			continue
		}

		if path, err := base64.StdEncoding.DecodeString(fields[2]); err == nil {
			hashes[string(path)] = strings.ToLower(fields[1])
		}
	}

	return hashes
}
