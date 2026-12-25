// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package exfat

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
)

// entrySet makes the directory entries of a file or folder (without the checksums, which the reader leaves to fsck).
func entrySet(e exfatEntry) []byte {
	name := utf16.Encode([]rune(e.name))
	n := 2 + (len(name)+14)/15
	b := make([]byte, 32*n)
	le := binary.LittleEndian
	b[0], b[1] = exfatFile, byte(n-1)

	if e.dir {
		b[4] = 0x10
	}

	b[32], b[33], b[35] = exfatStream, 1, byte(len(name))

	if e.contiguous {
		b[33] |= 2
	}

	le.PutUint64(b[40:], e.valid)
	le.PutUint32(b[52:], e.first)
	le.PutUint64(b[56:], e.size)

	for i, u := range name {
		if i%15 == 0 {
			b[64+i/15*32] = exfatName
		}

		le.PutUint16(b[64+i/15*32+2+i%15*2:], u)
	}

	return b
}

// The reader finds files in folders, follows the FAT, and reads zeros where nothing has been written yet.
func TestRead(t *testing.T) {
	if _, err := exec.LookPath("mkfs.exfat"); err != nil {
		t.Skip("no mkfs.exfat")
	}

	dir := t.TempDir()
	img := filepath.Join(dir, "fs.img")

	if err := (ExFAT{}).Mkfs(img, 64<<20, "TEST", 512, nil); err != nil {
		t.Fatal(err)
	}

	r, err := openExfat(img)

	if err != nil {
		t.Fatal(err)
	}

	defer r.f.Close()

	put := func(off int64, b []byte) {
		t.Helper()

		if err := image.WriteAt(img, off, b); err != nil {
			t.Fatal(err)
		}
	}

	cluster := func(c uint32) int64 { return r.heapOff + int64(c-2)*r.csize }

	data := pattern.Bytes(1, 2, int(r.csize)+100)
	const folder, whole, chained, next, partly = 1000, 1001, 1003, 1010, 1011
	long := "a name of more than fifteen letters, ünïcødé.txt"
	root, err := r.cluster(r.root)

	if err != nil {
		t.Fatal(err)
	}

	put(cluster(r.root)+int64(bytes.IndexByte(everyEntry(root), 0))*32,
		entrySet(exfatEntry{name: "folder", dir: true, first: folder, valid: uint64(r.csize), size: uint64(r.csize), contiguous: true}))

	size := uint64(len(data))

	put(cluster(folder), bytes.Join([][]byte{
		entrySet(exfatEntry{name: "whole", first: whole, valid: size, size: size, contiguous: true}),
		entrySet(exfatEntry{name: long, first: chained, valid: size, size: size}),
		entrySet(exfatEntry{name: "partly", first: partly, valid: 10, size: 100, contiguous: true}),
		entrySet(exfatEntry{name: "empty"}),
	}, nil))

	put(cluster(whole), data)
	put(cluster(chained), data[:r.csize])
	put(cluster(next), data[r.csize:])
	put(cluster(partly), bytes.Repeat([]byte("x"), 100))
	put(r.fatOff+chained*4, binary.LittleEndian.AppendUint32(nil, next))

	got, err := ExFAT{}.Read(img, dir)

	if err != nil {
		t.Fatal(err)
	}

	want := image.Files{"folder/whole": data, "folder/" + long: data, "folder/empty": nil,
		"folder/partly": append(bytes.Repeat([]byte("x"), 10), make([]byte, 90)...)}

	if p := image.CompareTrees(want.Hash(), got); len(p) > 0 {
		t.Error(p)
	}
}

// everyEntry is the type of each entry of a directory.
func everyEntry(dir []byte) (types []byte) {
	for i := 0; i < len(dir); i += 32 {
		types = append(types, dir[i])
	}

	return types
}
