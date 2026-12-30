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

// TestMappedMetadata makes a file's block map point at the inode table, on volumes without checksums.
// Neither writing to the file nor deleting it may change the table or free its blocks.
func TestMappedMetadata(t *testing.T) {
	walker := buildWalker(t)

	for _, test := range []struct {
		name, features string
		pointer        int64 // offset of the first block's number in the inode
	}{
		{"extents", "extent,^metadata_csum,^uninit_bg,^64bit,^orphan_file", 0x28 + 12 + 8},
		{"block map", "^extent,^flex_bg,^metadata_csum,^uninit_bg,^64bit,^orphan_file,^huge_file", 0x28},
	} {
		t.Run(test.name, func(t *testing.T) {
			img := filepath.Join(t.TempDir(), "fs.img")

			runCommand(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-I", "256", "-O", test.features, img, "64M")
			runScript(t, walker, img, "create a 644\nwrite a 0 4096 1\ncommit\n")

			data := readFile(t, img)
			first := data[4096:]
			bitmap := int64(binary.LittleEndian.Uint32(first)) * 4096
			table := binary.LittleEndian.Uint32(first[8:])
			inode := int64(table)*4096 + 11*256
			target := table + 5 // unused inodes, which nothing else reads or writes

			if binary.LittleEndian.Uint32(data[inode+test.pointer:]) == 0 {
				t.Fatal("this isn't where the block number is")
			}

			binary.LittleEndian.PutUint32(data[inode+test.pointer:], target)
			writeFile(t, img, data)

			script := img + ".script"

			for _, action := range []string{"write a 0 4096 2\ncommit\n", "unlink a\ncommit\n"} {
				writeFile(t, script, []byte(action))

				out, _ := exec.Command(walker, "-v", "-w", img, "run", script).CombinedOutput()

				if !strings.Contains(string(out), "corruption: ") {
					t.Errorf("%q: the damage wasn't noticed:\n%s", action, getTail(string(out)))
				}

				after := readFile(t, img)
				at := int64(target) * 4096

				if !bytes.Equal(after[at:at+4096], data[at:at+4096]) {
					t.Errorf("%q: the inode table has been overwritten", action)
				}

				if after[bitmap+int64(target)/8]&(1<<(target%8)) == 0 {
					t.Errorf("%q: a block of the inode table has been freed", action)
				}
			}
		})
	}
}
