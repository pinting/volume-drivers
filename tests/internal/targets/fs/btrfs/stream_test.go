// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type attr struct {
	id    int
	value any
}

// cmd encodes a command in the same way as WinBtrfs and Linux.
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

func createStream(cmds ...[]byte) []byte {
	end := "\x00\x00\x00\x00\x15\x00\x50\x6c\xc9\x9d"

	return slices.Concat([]byte(streamMagic), bytes.Join(cmds, nil), []byte(end))
}

const (
	uuid1 = "1111111111111111"
	uuid2 = "2222222222222222"
)

var (
	ino       = attr{attrIno, 300}
	when      = "\x07\x00\x00\x00\x00\x00\x00\x00\x09\x00\x00\x00" // 7 s, 9 ns
	fromFirst = attr{attrCloneUUID, uuid1}
)

// createFull creates a stream for a new subvolume.
func createFull(cmds ...[]byte) []byte {
	subvol := cmd(cmdSubvol, attr{attrPath, "s"}, attr{attrUUID, uuid1}, attr{attrCTransID, 5})

	return createStream(append([][]byte{subvol}, cmds...)...)
}

// createIncremental creates a stream for a snapshot of the first subvolume.
func createIncremental(cmds ...[]byte) []byte {
	snapshot := cmd(cmdSnapshot, attr{attrPath, "t"}, attr{attrUUID, uuid2}, attr{attrCTransID, 6}, fromFirst, attr{attrCloneCTransID, 5})

	return createStream(append([][]byte{snapshot}, cmds...)...)
}

// createClone returns a command that clones dir/file from its second block onwards to name.
func createClone(size int) []byte {
	return cmd(cmdClone, attr{attrPath, "name"}, attr{attrFileOffset, 0}, attr{attrCloneLen, size},
		fromFirst, attr{attrCloneCTransID, 5}, attr{attrClonePath, "dir/file"}, attr{attrCloneOffset, 4096})
}

func listBaseCommands() [][]byte {
	return [][]byte{
		cmd(cmdMkdir, ino, attr{attrPath, "o1"}),
		cmd(cmdRename, attr{attrPath, "o1"}, attr{attrPathTo, "dir"}),
		cmd(cmdMkfile, ino, attr{attrPath, "o2"}),
		cmd(cmdRename, attr{attrPath, "o2"}, attr{attrPathTo, "dir/file"}),
		cmd(cmdWrite, attr{attrPath, "dir/file"}, attr{attrFileOffset, 4096}, attr{attrData, strings.Repeat("x", 5000)}),
		cmd(cmdLink, attr{attrPath, "name"}, attr{attrPathLink, "dir/file"}),
		cmd(cmdSymlink, ino, attr{attrPath, "sym"}, attr{attrPathLink, "nowhere"}),
		cmd(cmdMknod, ino, attr{attrPath, "dev"}, attr{attrMode, 0o060600}, attr{attrRdev, 8<<8 | 17}),
	}
}

func receive(t *testing.T, r *Receiver, stream []byte) (*Subvolume, Commands) {
	t.Helper()

	subvolume, count, err := r.Receive(stream)

	if err != nil {
		t.Fatal(err)
	}

	return subvolume, count
}

func TestReceive(t *testing.T) {
	var r Receiver

	s, count := receive(t, &r, createFull(listBaseCommands()...))
	file, dev := s.Find("name"), s.Find("dev")

	if file == nil || file != s.Find("dir/file") || file.Size != 9096 || file.Mtime != "" || count["rename"] != 2 {
		t.Fatalf("%+v %v", file, count)
	}

	if dev.Type != 'b' || dev.Major != 8 || dev.Minor != 17 {
		t.Fatalf("%+v", dev)
	}

	if problems := s.Compare(s); len(problems) != 0 {
		t.Fatal(problems)
	}
}

func TestReceiveIncremental(t *testing.T) {
	var r Receiver

	parent, _ := receive(t, &r, createFull(listBaseCommands()...))
	s, _ := receive(t, &r, createIncremental(
		cmd(cmdUnlink, attr{attrPath, "name"}),
		cmd(cmdMkfile, ino, attr{attrPath, "name"}),
		createClone(5000),
		cmd(cmdUtimes, attr{attrPath, "name"}, attr{attrMtime, when}, attr{attrAtime, when}, attr{attrCtime, when}),
	))

	file := s.Find("name")

	if file.Size != 5000 || file.Mtime != "7.9" || string(file.data) != strings.Repeat("x", 5000) {
		t.Fatalf("%+v", file)
	}

	if old := parent.Find("name"); old != parent.Find("dir/file") || old.Size != 9096 {
		t.Fatal("the parent has changed")
	}

	if len(parent.Compare(s)) == 0 {
		t.Fatal("different subvolumes compare equal")
	}
}

func TestReceiveRefuses(t *testing.T) {
	var r Receiver

	receive(t, &r, createFull(listBaseCommands()...))

	orphan := cmd(cmdSnapshot, attr{attrPath, "t"}, attr{attrUUID, uuid2}, attr{attrCTransID, 6},
		attr{attrCloneUUID, uuid2}, attr{attrCloneCTransID, 5})

	empty := createIncremental()

	for what, stream := range map[string][]byte{
		"no such parent":     createStream(orphan),
		"no subvolume":       createStream(cmd(cmdMkfile, ino, attr{attrPath, "x"})),
		"two subvolumes":     createIncremental(orphan),
		"path missing":       createIncremental(cmd(cmdUnlink, attr{attrPath, "gone"})),
		"name taken":         createIncremental(cmd(cmdMkfile, ino, attr{attrPath, "name"})),
		"rename onto a file": createIncremental(cmd(cmdRename, attr{attrPath, "sym"}, attr{attrPathTo, "name"})),
		"into itself":        createIncremental(cmd(cmdRename, attr{attrPath, "dir"}, attr{attrPathTo, "dir/x"})),
		"not empty":          createIncremental(cmd(cmdRmdir, attr{attrPath, "dir"})),
		"unlinked directory": createIncremental(cmd(cmdUnlink, attr{attrPath, "dir"})),
		"symlink's mode":     createIncremental(cmd(cmdChmod, attr{attrPath, "sym"}, attr{attrMode, 0o644})),
		"attribute missing":  createIncremental(cmd(cmdChmod, attr{attrPath, "name"})),
		"clone too long":     createIncremental(createClone(8192)),
		"no end":             empty[:len(empty)-10],
		"after it":           append(createIncremental(), 0),
		"checksum":           bytes.Replace(createIncremental(cmd(cmdRmdir, attr{attrPath, "abc"})), []byte("abc"), []byte("dir"), 1),
		"no version":         []byte("btrfs-stream\x00"),
	} {
		if _, _, err := r.Receive(stream); err == nil {
			t.Errorf("%s: no error", what)
		}
	}
}

// TestDumpStream checks that Linux's tools get the same from this test's streams as our receiver.
func TestDumpStream(t *testing.T) {
	requireProgs(t)

	var r Receiver

	stream := createFull(listBaseCommands()...)
	_, want := receive(t, &r, stream)
	path := filepath.Join(t.TempDir(), "stream")

	if err := os.WriteFile(path, stream, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := DumpStream(path)

	if err != nil {
		t.Fatal(err)
	}

	for name, count := range want {
		if got[name] != count && name != "end" {
			t.Errorf("%s: %d, btrfs receive saw %d", name, count, got[name])
		}
	}
}

// TestReadSubvolumes checks what ReadSubvolumes returns for an image.
func TestReadSubvolumes(t *testing.T) {
	requireProgs(t)

	const name = "ünicöde with space"

	dir := t.TempDir()
	source := filepath.Join(dir, "src", "sub")
	img := filepath.Join(dir, "img")
	failed := errors.Join(
		os.MkdirAll(filepath.Join(source, "a", "b"), 0o750),
		os.WriteFile(filepath.Join(source, "a", "b", name), []byte("content"), 0o640),
		os.Link(filepath.Join(source, "a", "b", name), filepath.Join(source, "link")),
		os.Symlink("a/b", filepath.Join(source, "sym")),
		New("--rootdir", filepath.Dir(source), "--subvol", "rw:sub").Mkfs(img, 128<<20, "T", 512, nil),
	)

	if failed != nil {
		t.Fatal(failed)
	}

	restored, err := Restore(img, dir)

	if err != nil {
		t.Fatal(err)
	}

	subvolumes, err := ReadSubvolumes(img, restored, "sub")

	if err != nil {
		t.Fatal(err)
	}

	s := subvolumes["sub"]
	file := s.Find("link")

	if file == nil || file != s.Find("a/b/"+name) || file.Size != 7 || file.Type != 'f' || file.Mode != 0o640 {
		t.Errorf("the file: %+v", file)
	}

	if s.Find("a").Mode != 0o750 || s.Find("sym").Target != "a/b" || len(s.Root.Entries) != 3 {
		t.Errorf("the rest: %+v", s.Root)
	}
}

func requireProgs(t *testing.T) {
	if _, err := exec.LookPath("mkfs.btrfs"); err != nil {
		t.Skip("no btrfs-progs")
	}
}

func TestUnescape(t *testing.T) {
	if s := unescape(`\000\033a\ b\\\n\377\e`); s != "\x00\x1ba b\\\n\xff\x1b" {
		t.Fatalf("%q", s)
	}
}
