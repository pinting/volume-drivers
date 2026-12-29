// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// offsets of fields in the first superblock
const (
	superStart    = 1024
	superFree     = superStart + 0x0C // number of free blocks
	superUUID     = superStart + 0x68
	superHashSeed = superStart + 0xEC
	superOptions  = superStart + 0x200 // mount options, which begin in the second sector
	superSeed     = superStart + 0x270 // seed for checksums
	superChecksum = superStart + 0x3FC
)

// tornVolume is a volume with a journal that needs recovery.
type tornVolume struct {
	name      string
	blockSize string
	features  string
	backups   []int // offsets of the backup superblocks
}

// tornCase describes what's wrong with the superblock.
type tornCase struct {
	name    string
	damage  []int // offsets of the bytes to invert
	backups bool  // also corrupt the checksums of the backups
	refused bool
	moved   bool // names in directories are looked for in the wrong places, so the files are different
	garbled int  // offset of 16 bytes to invert, which the mount has to restore
}

// journalStart is how the superblock of a journal begins: the magic number and the block's type.
var journalStart = []byte{0xC0, 0x3B, 0x39, 0x98, 0, 0, 0, 4}

// TestTornSuper mounts a volume whose superblock was half written during a power cut, i.e. it has
// the counters of one version and the checksum of another. If a backup confirms the fields that
// never change, or the descriptor of the first group if there is no backup, the volume has to be
// mounted, with its journal recovered and the superblock rewritten. Otherwise it has to be refused
// with a reason, without writing anything.
func TestTornSuper(t *testing.T) {
	t.Parallel()

	walker := buildWalker(t)
	backups := []int{8193 * 1024, 24577 * 1024}

	for _, volume := range []tornVolume{
		{name: "backups", blockSize: "1024", features: "metadata_csum", backups: backups},
		{name: "sparse_super2", blockSize: "1024", features: "metadata_csum,sparse_super2", backups: backups},
		{name: "one group", blockSize: "4096", features: "metadata_csum"},
	} {
		t.Run(volume.name, func(t *testing.T) {
			t.Parallel()
			volume.check(t, walker)
		})
	}
}

func (v tornVolume) check(t *testing.T, walker string) {
	base := createImage(t, "32M", "-b", v.blockSize, "-J", "size=4", "-O", v.features)

	runEntries(t, walker, base, "create /a 644", "write /a 0 65536 1", "commit", "crash")

	want, stderr, code := runWalker(walker, nil, base, "walk")

	if code != 0 || !strings.HasPrefix(want, "a\t") {
		t.Fatalf("the image isn't as it should be: exit %d\n%s%s", code, want, getTail(stderr))
	}

	content := readFile(t, base)

	for _, at := range v.backups {
		if !bytes.Equal(content[at+0x38:at+0x3A], []byte{0x53, 0xEF}) {
			t.Fatalf("no backup superblock at %d", at)
		}
	}

	journal := bytes.Index(content, journalStart)

	if journal < 0 {
		t.Fatal("no journal superblock")
	}

	hasBackups := v.backups != nil

	for _, tc := range []tornCase{
		{name: "counters", damage: []int{superFree}},
		{name: "checksum", damage: []int{superChecksum}},
		{name: "uuid and seed", damage: []int{superUUID, superSeed}, refused: true},
		// the hash seed isn't covered by the descriptor
		{name: "hash seed", damage: []int{superHashSeed}, refused: hasBackups, moved: true},
		{name: "backups", damage: []int{superFree}, backups: true, refused: hasBackups},
		// encrypted with CBC in sectors of 4096 bytes, the 16 bytes after the tear are garbled as well
		{name: "options", damage: []int{superFree}, garbled: superOptions},
		{name: "journal", garbled: journal + 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			torn := bytes.Clone(content)

			for _, at := range tc.damage {
				torn[at] ^= 0xFF
			}

			if tc.garbled != 0 {
				for i := range 16 {
					torn[tc.garbled+i] ^= 0xFF
				}
			}

			if tc.backups {
				for _, at := range v.backups {
					torn[at+0x3FC] ^= 0xFF
				}
			}

			tc.check(t, walker, torn, want)
		})
	}
}

func (tc tornCase) check(t *testing.T, walker string, torn []byte, want string) {
	img := filepath.Join(t.TempDir(), "torn.img")

	writeFile(t, img, torn)

	readOnly, stderr, code := runWalker(walker, nil, "-v", img, "walk")

	if !bytes.Equal(readFile(t, img), torn) {
		t.Fatal("a read-only mount wrote to the image")
	}

	if tc.refused {
		if code != 3 || !strings.Contains(stderr, "superblock is damaged") {
			t.Fatalf("not refused as damaged: exit %d\n%s", code, getTail(stderr))
		}

		checkRefusedTorn(t, walker, img, torn)

		return
	}

	if code != 0 {
		t.Fatalf("read-only: exit %d\n%s", code, getTail(stderr))
	}

	written, stderr, code := runWalker(walker, nil, "-v", "-w", img, "walk")

	if code != 0 {
		t.Fatalf("read-write: exit %d\n%s", code, getTail(stderr))
	}

	if tc.moved {
		return
	}

	if readOnly != want || written != want {
		t.Errorf("the files differ:\nwant %s\nread-only %s\nread-write %s", want, readOnly, written)
	}

	if tc.garbled != 0 && !bytes.Equal(readFile(t, img)[tc.garbled:tc.garbled+16], make([]byte, 16)) {
		t.Error("the garbled bytes are still there")
	}

	checkImage(t, img, "the read-write mount")
}

// checkRefusedTorn checks that a read-write mount is also refused and doesn't write anything.
func checkRefusedTorn(t *testing.T, walker, img string, torn []byte) {
	t.Helper()

	_, _, code := runWalker(walker, nil, "-w", img, "walk")

	if code != 3 {
		t.Fatalf("the read-write mount: exit %d, want 3", code)
	}

	if !bytes.Equal(readFile(t, img), torn) {
		t.Fatal("a refused volume was written")
	}
}
