// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestDamagedBitmap clears the block bitmap of the first group, on a volume without checksums. Nothing
// but the metadata itself shows that this is wrong. A new file mustn't be written over the inode tables.
func TestDamagedBitmap(t *testing.T) {
	walker := buildWalker(t)

	for _, features := range []string{"^metadata_csum,^uninit_bg,^64bit,^orphan_file", "^metadata_csum,^uninit_bg,^64bit,^flex_bg"} {
		img := filepath.Join(t.TempDir(), "fs.img")

		runCommand(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-O", features, img, "64M")
		runScript(t, walker, img, "create a 644\nwrite a 0 50000 1\ncommit\n")

		data := readFile(t, img)
		first := data[4096:] // the first group's descriptor
		bitmap := int64(binary.LittleEndian.Uint32(first)) * 4096
		table := int64(binary.LittleEndian.Uint32(first[8:])) * 4096
		inodes := bytes.Clone(data[table : table+4096])

		clear(data[bitmap : bitmap+4096])
		writeFile(t, img, data)

		script := img + ".script"

		writeFile(t, script, []byte("create b 644\nwrite b 0 64000000 2\ncommit\n"))

		out, _ := exec.Command(walker, "-v", "-w", img, "run", script).CombinedOutput()

		if !strings.Contains(string(out), "metadata marked as free") {
			t.Errorf("%s: the damage wasn't noticed:\n%s", features, getTail(string(out)))
		}

		after := readFile(t, img)

		// b's inode is in the same block, but a's comes before it
		if !bytes.Equal(after[table+10*256:table+12*256], inodes[10*256:12*256]) {
			t.Errorf("%s: the inode table has been overwritten", features)
		}
	}
}

// TestDamagedInodeBitmap does the same with the inode bitmap. A new file mustn't get the inode of an old one.
func TestDamagedInodeBitmap(t *testing.T) {
	walker := buildWalker(t)
	img := filepath.Join(t.TempDir(), "fs.img")

	runCommand(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-O", "^metadata_csum,^uninit_bg,^64bit,^orphan_file", img, "300M")
	runScript(t, walker, img, "create a 644\nwrite a 0 50000 1\ncommit\n")

	data := readFile(t, img)
	first := data[4096:]
	bitmap := int64(binary.LittleEndian.Uint32(first[4:])) * 4096
	table := int64(binary.LittleEndian.Uint32(first[8:])) * 4096
	inodes := bytes.Clone(data[table+10*256 : table+12*256]) // lost+found and a

	clear(data[bitmap : bitmap+100])
	writeFile(t, img, data)

	script := img + ".script"

	writeFile(t, script, []byte("create b 644\ncreate c 644\ncommit\n"))

	out, _ := exec.Command(walker, "-v", "-w", img, "run", script).CombinedOutput()

	if !strings.Contains(string(out), "an inode in use is marked as free") {
		t.Errorf("the damage wasn't noticed:\n%s", getTail(string(out)))
	}

	if !bytes.Equal(readFile(t, img)[table+10*256:table+12*256], inodes) {
		t.Error("the inode of an existing file has been reused")
	}
}
