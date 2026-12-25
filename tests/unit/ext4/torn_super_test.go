// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTornSuper mounts a volume whose superblock a power cut has left half written: the counters of one version with
// the checksum of another. If a backup (or, without one, the first group's descriptor) vouches for the fields that
// never change, it's mounted, its journal recovered and the superblock written anew. Else it's refused with a reason,
// and nothing is written.
func TestTornSuper(t *testing.T) {
	t.Parallel()

	walker := e4walk(t)
	const (
		super      = 1024
		freeBlocks = super + 0x0C
		uuid       = super + 0x68
		hashSeed   = super + 0xEC
		seed       = super + 0x270 // (of the checksums)
		checksum   = super + 0x3FC
	)

	for _, vol := range []struct {
		name, blockSize, features string
		backups                   []int
	}{
		{"backups", "1024", "metadata_csum", []int{8193 * 1024, 24577 * 1024}},
		{"sparse_super2", "1024", "metadata_csum,sparse_super2", []int{8193 * 1024, 24577 * 1024}},
		{"one group", "4096", "metadata_csum", nil},
	} {
		t.Run(vol.name, func(t *testing.T) {
			t.Parallel()

			base := filepath.Join(t.TempDir(), "base.img")

			run(t, "mkfs.ext4", "-q", "-F", "-b", vol.blockSize, "-J", "size=4", "-O", vol.features, base, "32M")
			runScript(t, walker, base, "create /a 644\nwrite /a 0 65536 1\ncommit\ncrash\n")

			want, se, code := walkerRun(walker, nil, base, "walk")

			if code != 0 || !strings.HasPrefix(want, "a\t") {
				t.Fatalf("the image isn't as it should be: exit %d\n%s%s", code, want, tail(se))
			}

			image, err := os.ReadFile(base)

			if err != nil {
				t.Fatal(err)
			}

			for _, at := range vol.backups {
				if !bytes.Equal(image[at+0x38:at+0x3A], []byte{0x53, 0xEF}) {
					t.Fatalf("no backup superblock at %d", at)
				}
			}

			for _, tc := range []struct {
				name    string
				damage  []int // offsets of bytes that are inverted
				backups bool  // the backups' checksums too
				refused bool
			}{
				{"counters", []int{freeBlocks}, false, false},
				{"checksum", []int{checksum}, false, false},
				{"uuid and seed", []int{uuid, seed}, false, true},
				{"hash seed", []int{hashSeed}, false, vol.backups != nil}, // (a descriptor knows nothing of it)
				{"backups", []int{freeBlocks}, true, vol.backups != nil},
			} {
				t.Run(tc.name, func(t *testing.T) {
					img := filepath.Join(t.TempDir(), "torn.img")
					torn := bytes.Clone(image)

					for _, at := range tc.damage {
						torn[at] ^= 0xFF
					}

					if tc.backups {
						for _, at := range vol.backups {
							torn[at+0x3FC] ^= 0xFF
						}
					}

					if err := os.WriteFile(img, torn, 0o644); err != nil {
						t.Fatal(err)
					}

					ro, se, code := walkerRun(walker, nil, "-v", img, "walk")

					if after, _ := os.ReadFile(img); !bytes.Equal(after, torn) {
						t.Fatal("a read-only mount wrote to the image")
					}

					if tc.refused {
						if code != 3 || !strings.Contains(se, "superblock is damaged") {
							t.Fatalf("not refused as damaged: exit %d\n%s", code, tail(se))
						}

						if _, _, code = walkerRun(walker, nil, "-w", img, "walk"); code != 3 {
							t.Fatalf("the read-write mount: exit %d, want 3", code)
						}

						if after, _ := os.ReadFile(img); !bytes.Equal(after, torn) {
							t.Fatal("a refused volume was written")
						}

						return
					}

					if code != 0 {
						t.Fatalf("read-only: exit %d\n%s", code, tail(se))
					}

					rw, se, code := walkerRun(walker, nil, "-v", "-w", img, "walk")

					if code != 0 {
						t.Fatalf("read-write: exit %d\n%s", code, tail(se))
					}

					if tc.name != "hash seed" && (ro != want || rw != want) {
						t.Errorf("the files differ:\nwant %s\nread-only %s\nread-write %s", want, ro, rw)
					}

					if tc.name != "hash seed" {
						fsck(t, img, "the read-write mount")
					}
				})
			}
		})
	}
}
