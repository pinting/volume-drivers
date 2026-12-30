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

// TestOverlappingMetadata gives two groups the same inode table, on a volume without checksums. It
// mustn't be written to, as a file made in one group would replace one of the other.
func TestOverlappingMetadata(t *testing.T) {
	walker := buildWalker(t)
	img := filepath.Join(t.TempDir(), "fs.img")

	runCommand(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-O", "^metadata_csum,^uninit_bg,^64bit", img, "300M")

	data := readFile(t, img)

	copy(data[4096+2*32+8:4096+2*32+12], data[4096+32+8:]) // the third group's table is the second one's
	writeFile(t, img, data)

	script := img + ".script"

	writeFile(t, script, []byte("create b 644\ncommit\n"))

	out, _ := exec.Command(walker, "-v", "-w", img, "run", script).CombinedOutput()

	if !strings.Contains(string(out), "mounted read-only") {
		t.Errorf("not mounted read-only:\n%s", getTail(string(out)))
	}

	if !bytes.Equal(readFile(t, img), data) {
		t.Error("the volume has been written to")
	}
}

// TestOrphansWithErrors mounts a volume that has an orphan and is marked as having errors. As in Linux,
// the orphan is left alone until e2fsck has been run.
func TestOrphansWithErrors(t *testing.T) {
	walker := buildWalker(t)
	img := filepath.Join(t.TempDir(), "fs.img")

	runCommand(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-O", "^metadata_csum,^uninit_bg,^64bit,^orphan_file", img, "64M")
	runScript(t, walker, img, "create a 644\nwrite a 0 50000 1\nunlink a\ncreate b 644\nwrite b 0 50000 1\ncommit\n")

	data := readFile(t, img)
	table := int64(binary.LittleEndian.Uint32(data[4096+8:])) * 4096
	inode := data[table+11*256:]

	if binary.LittleEndian.Uint16(inode[0x1A:]) != 1 {
		t.Fatal("this isn't b's inode")
	}

	binary.LittleEndian.PutUint16(inode[0x1A:], 0)           // no links
	binary.LittleEndian.PutUint32(inode[0x14:], 0)           // the end of the list
	binary.LittleEndian.PutUint32(data[1024+0xE8:], 12)      // s_last_orphan
	binary.LittleEndian.PutUint16(data[1024+0x3A:], 1|2)     // valid, with errors
	before := bytes.Clone(data[table+11*256 : table+12*256]) // b
	writeFile(t, img, data)

	out := runScript(t, walker, img, "commit\n")

	if !strings.Contains(out, "left for e2fsck") {
		t.Errorf("no message about the orphans:\n%s", getTail(out))
	}

	if !bytes.Equal(readFile(t, img)[table+11*256:table+12*256], before) {
		t.Error("the orphan has been changed")
	}

	// e2fsck deletes it, and leaves nothing else to repair
	exec.Command("e2fsck", "-fy", img).Run()
	checkImage(t, img, "repairing the volume")
}
