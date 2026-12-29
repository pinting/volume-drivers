// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package exfat

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"unicode/utf16"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
)

// TestReadFiles checks that the reader finds files in directories, follows the FAT, and returns
// zeroes for parts that haven't been written.
func TestReadFiles(t *testing.T) {
	const folder, whole, chained, next, partly = 1000, 1001, 1003, 1010, 1011 // cluster numbers
	const longName = "a name of more than fifteen letters, ünïcødé.txt"

	r := createImage(t)
	data := pattern.Bytes(1, 2, int(r.clusterSize)+100)
	size, clusterSize := uint64(len(data)), uint64(r.clusterSize)
	letters := bytes.Repeat([]byte("x"), 100)

	put(t, r, r.root, findRootEnd(t, r),
		createEntrySet(entry{name: "folder", dir: true, first: folder, valid: clusterSize, size: clusterSize, contiguous: true}))

	put(t, r, folder, 0, slices.Concat(
		createEntrySet(entry{name: "whole", first: whole, valid: size, size: size, contiguous: true}),
		createEntrySet(entry{name: longName, first: chained, valid: size, size: size}),
		createEntrySet(entry{name: "partly", first: partly, valid: 10, size: 100, contiguous: true}),
		createEntrySet(entry{name: "empty"}),
	))

	put(t, r, whole, 0, data)
	put(t, r, chained, 0, data[:r.clusterSize])
	put(t, r, next, 0, data[r.clusterSize:])
	put(t, r, partly, 0, letters)

	if _, err := r.file.WriteAt(le.AppendUint32(nil, next), r.fatOff+chained*4); err != nil {
		t.Fatal(err)
	}

	got, err := ExFAT{}.ReadFiles(r.file.Name(), t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	want := image.Files{
		"folder/whole":       data,
		"folder/" + longName: data,
		"folder/empty":       nil,
		"folder/partly":      append(letters[:10:10], make([]byte, 90)...),
	}

	if problems := image.CompareTrees(want.Hash(), got); len(problems) > 0 {
		t.Error(problems)
	}
}

// createImage creates a filesystem and returns a reader for it, whose file is also writable.
func createImage(t *testing.T) *reader {
	if _, err := exec.LookPath("mkfs.exfat"); err != nil {
		t.Skip("no mkfs.exfat")
	}

	img := filepath.Join(t.TempDir(), "fs.img")

	if err := (ExFAT{}).Mkfs(img, 64<<20, "TEST", 512, nil); err != nil {
		t.Fatal(err)
	}

	r, err := openReader(img)

	if err != nil {
		t.Fatal(err)
	}

	r.file.Close()

	r.file, err = os.OpenFile(img, os.O_RDWR, 0)

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { r.file.Close() })

	return r
}

// put writes data to a cluster.
func put(t *testing.T, r *reader, cluster uint32, off int64, data []byte) {
	t.Helper()

	if _, err := r.file.WriteAt(data, r.heapOff+int64(cluster-2)*r.clusterSize+off); err != nil {
		t.Fatal(err)
	}
}

// findRootEnd returns the location of the first unused entry in the root directory.
func findRootEnd(t *testing.T, r *reader) int64 {
	data, err := r.readCluster(r.root)

	if err != nil {
		t.Fatal(err)
	}

	for off := 0; off < len(data); off += entrySize {
		if data[off] == 0 {
			return int64(off)
		}
	}

	t.Fatal("the root directory is full")

	return 0
}

// createEntrySet returns the directory entries for a file or directory. It leaves out the
// checksums, as our reader doesn't check these but relies on fsck.
func createEntrySet(e entry) []byte {
	name := utf16.Encode([]rune(e.name))
	count := 2 + (len(name)+14)/15
	set := make([]byte, entrySize*count)
	set[0] = fileEntry
	set[1] = byte(count - 1)

	if e.dir {
		set[4] = 0x10
	}

	stream := set[entrySize:]
	stream[0] = streamEntry
	stream[1] = 1
	stream[3] = byte(len(name))

	if e.contiguous {
		stream[1] |= 2
	}

	le.PutUint64(stream[8:], e.valid)
	le.PutUint32(stream[20:], e.first)
	le.PutUint64(stream[24:], e.size)

	for i, unit := range name {
		part := set[(2+i/15)*entrySize:]
		part[0] = nameEntry

		le.PutUint16(part[2+i%15*2:], unit)
	}

	return set
}
