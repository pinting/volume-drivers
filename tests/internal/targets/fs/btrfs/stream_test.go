// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type attr struct {
	id    int
	value any
}

// cmd encodes a command as WinBtrfs and Linux do.
func cmd(id int, attrs ...attr) []byte {
	b := make([]byte, 10)

	for _, a := range attrs {
		var v []byte

		switch x := a.value.(type) {
		case string:
			v = []byte(x)
		case int:
			v = binary.LittleEndian.AppendUint64(nil, uint64(x))
		}

		b = binary.LittleEndian.AppendUint16(b, uint16(a.id))
		b = binary.LittleEndian.AppendUint16(b, uint16(len(v)))
		b = append(b, v...)
	}

	binary.LittleEndian.PutUint32(b, uint32(len(b)-10))
	binary.LittleEndian.PutUint16(b[4:], uint16(id))
	binary.LittleEndian.PutUint32(b[6:], crc32c(b))

	return b
}

func stream(cmds ...[]byte) []byte {
	return append([]byte(streamMagic), append(bytes.Join(cmds, nil), "\x00\x00\x00\x00\x15\x00\x50\x6c\xc9\x9d"...)...)
}

var (
	id1 = strings.Repeat("1", 16)
	id2 = strings.Repeat("2", 16)
	ino = attr{aIno, 300}
	at  = attr{aMtime, "\x07\x00\x00\x00\x00\x00\x00\x00\x09\x00\x00\x00"}
)

func full(cmds ...[]byte) []byte {
	return stream(append([][]byte{cmd(cSubvol, attr{aPath, "s"}, attr{aUUID, id1}, attr{aCTransID, 5})}, cmds...)...)
}

func base() [][]byte {
	return [][]byte{
		cmd(cMkdir, ino, attr{aPath, "o1"}), cmd(cRename, attr{aPath, "o1"}, attr{aPathTo, "dir"}),
		cmd(cMkfile, ino, attr{aPath, "o2"}), cmd(cRename, attr{aPath, "o2"}, attr{aPathTo, "dir/file"}),
		cmd(cWrite, attr{aPath, "dir/file"}, attr{aFileOffset, 4096}, attr{aData, strings.Repeat("x", 5000)}),
		cmd(cLink, attr{aPath, "name"}, attr{aPathLink, "dir/file"}),
		cmd(cSymlink, ino, attr{aPath, "sym"}, attr{aPathLink, "nowhere"}),
		cmd(cMknod, ino, attr{aPath, "dev"}, attr{aMode, 0o060600}, attr{aRdev, 8<<8 | 17}),
	}
}

func TestReceive(t *testing.T) {
	var r Receiver
	s, n, err := r.Receive(full(base()...))

	if err != nil {
		t.Fatal(err)
	}

	f := s.Root.Entries["name"]

	if f == nil || f != s.Root.Entries["dir"].Entries["file"] || f.Size != 9096 || f.Mtime != "" || n["rename"] != 2 {
		t.Fatalf("%+v %v", f, n)
	}

	if d := s.Root.Entries["dev"]; d.Type != 'b' || d.Major != 8 || d.Minor != 17 {
		t.Fatalf("%+v", d)
	}

	if p := s.Compare(s); len(p) != 0 {
		t.Fatal(p)
	}

	from := attr{aCloneUUID, id1}
	snap := func(cmds ...[]byte) []byte {
		return stream(append([][]byte{cmd(cSnapshot, attr{aPath, "t"}, attr{aUUID, id2}, attr{aCTransID, 6}, from, attr{aCloneCTransID, 5})}, cmds...)...)
	}

	u, _, err := r.Receive(snap(
		cmd(cUnlink, attr{aPath, "name"}),
		cmd(cMkfile, ino, attr{aPath, "name"}),
		cmd(cClone, attr{aPath, "name"}, attr{aFileOffset, 0}, attr{aCloneLen, 904 + 4096}, from, attr{aCloneCTransID, 5},
			attr{aClonePath, "dir/file"}, attr{aCloneOffset, 4096}),
		cmd(cUtimes, attr{aPath, "name"}, at, attr{aAtime, at.value}, attr{aCtime, at.value})))

	if err != nil {
		t.Fatal(err)
	}

	if n := u.Root.Entries["name"]; n.Size != 5000 || n.Mtime != "7.9" || string(n.data) != strings.Repeat("x", 5000) {
		t.Fatalf("%+v", n)
	}

	if s.Root.Entries["name"] != f || f.Size != 9096 {
		t.Fatal("the parent has changed")
	}

	if p := s.Compare(u); len(p) == 0 {
		t.Fatal("different subvolumes compare equal")
	}

	for what, bad := range map[string][]byte{
		"no such parent":     stream(cmd(cSnapshot, attr{aPath, "t"}, attr{aUUID, id2}, attr{aCTransID, 6}, attr{aCloneUUID, id2}, attr{aCloneCTransID, 5})),
		"path missing":       snap(cmd(cUnlink, attr{aPath, "gone"})),
		"name taken":         snap(cmd(cMkfile, ino, attr{aPath, "name"})),
		"rename onto a file": snap(cmd(cRename, attr{aPath, "sym"}, attr{aPathTo, "name"})),
		"into itself":        snap(cmd(cRename, attr{aPath, "dir"}, attr{aPathTo, "dir/x"})),
		"not empty":          snap(cmd(cRmdir, attr{aPath, "dir"})),
		"unlinked directory": snap(cmd(cUnlink, attr{aPath, "dir"})),
		"symlink's mode":     snap(cmd(cChmod, attr{aPath, "sym"}, attr{aMode, 0o644})),
		"attribute missing":  snap(cmd(cChmod, attr{aPath, "name"})),
		"clone too long": snap(cmd(cClone, attr{aPath, "name"}, attr{aFileOffset, 0}, attr{aCloneLen, 8192}, from, attr{aCloneCTransID, 5},
			attr{aClonePath, "dir/file"}, attr{aCloneOffset, 4096})),
		"no end":     snap()[:len(snap())-10],
		"after it":   append(snap(), 0),
		"checksum":   bytes.Replace(snap(cmd(cRmdir, attr{aPath, "abc"})), []byte("abc"), []byte("dir"), 1),
		"no version": []byte("btrfs-stream\x00"),
	} {
		if _, _, err := r.Receive(bad); err == nil {
			t.Errorf("%s: no error", what)
		}
	}
}

// Linux's tools read the streams of this test as the receiver does, and what ReadSubvolumes says of an image is true.
func TestAgainstBtrfsProgs(t *testing.T) {
	if _, err := exec.LookPath("mkfs.btrfs"); err != nil {
		t.Skip("no btrfs-progs")
	}

	dir := t.TempDir()
	p := filepath.Join(dir, "stream")
	b := full(base()...)

	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}

	var r Receiver
	_, want, err := r.Receive(b)

	if err != nil {
		t.Fatal(err)
	}

	got, err := DumpStream(p)

	if err != nil {
		t.Fatal(err)
	}

	for k, n := range want {
		if got[k] != n && k != "end" {
			t.Errorf("%s: %d, btrfs receive saw %d", k, n, got[k])
		}
	}

	src := filepath.Join(dir, "src", "sub")
	name := "ünicöde with space"

	for _, err := range []error{
		os.MkdirAll(filepath.Join(src, "a", "b"), 0o750),
		os.WriteFile(filepath.Join(src, "a", "b", name), []byte("content"), 0o640),
		os.Link(filepath.Join(src, "a", "b", name), filepath.Join(src, "link")),
		os.Symlink("a/b", filepath.Join(src, "sym")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	img := filepath.Join(dir, "img")

	if err := With("--rootdir", filepath.Dir(src), "--subvol", "rw:sub").Mkfs(img, 128<<20, "T", 512, nil); err != nil {
		t.Fatal(err)
	}

	out, err := Restore(img, dir)

	if err != nil {
		t.Fatal(err)
	}

	subs, err := ReadSubvolumes(img, out, "sub")

	if err != nil {
		t.Fatal(err)
	}

	root := subs["sub"].Root
	f := root.Entries["link"]

	if f == nil || f != root.Entries["a"].Entries["b"].Entries[name] || f.Size != 7 || f.Type != 'f' || f.Mode != 0o640 ||
		root.Entries["a"].Mode != 0o750 || root.Entries["sym"].Target != "a/b" || len(root.Entries) != 3 {
		t.Fatalf("%+v %+v", root, f)
	}
}

func TestUnescape(t *testing.T) {
	if s := unescape(`\000\033a\ b\\\n\377\e`); s != "\x00\x1ba b\\\n\xff\x1b" {
		t.Fatalf("%q", s)
	}
}
