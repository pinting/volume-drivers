// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	mmpClean = 0xff4d4d50
	mmpFsck  = 0xe24d4d50
)

// TestMMPJournal mounts a volume whose journal is to be recovered, as that of every volume that's mounted elsewhere
// seems to be. If multiple-mount protection finds another user, nothing may be written; if it finds none, the journal
// is recovered and the volume left as nobody's.
func TestMMPJournal(t *testing.T) {
	t.Parallel()

	walker := e4walk(t)
	base := filepath.Join(t.TempDir(), "base.img")

	run(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-J", "size=4", "-O", "mmp,^metadata_csum,^fast_commit", base, "32M")
	runScript(t, walker, base, "create /a 644\nwrite /a 0 65536 1\ncommit\ncrash\n")

	image, err := os.ReadFile(base)

	if err != nil {
		t.Fatal(err)
	}

	m := regexp.MustCompile(`MMP block number:\s+(\d+)`).FindStringSubmatch(run(t, "dumpe2fs", "-h", base))

	if m == nil {
		t.Fatal("no MMP block in dumpe2fs -h")
	}

	blk, _ := strconv.ParseInt(m[1], 10, 64)
	seqAt := blk*4096 + 4

	if seq := binary.LittleEndian.Uint32(image[seqAt:]); seq == mmpClean || seq == mmpFsck {
		t.Fatalf("after a crash the MMP sequence number is %#x", seq)
	}

	for _, tc := range []struct {
		name   string
		seq    uint32 // 0: as the crash left it
		update bool   // another system goes on updating it
		ro     bool
	}{
		{"e2fsck", mmpFsck, false, true},
		{"mounted elsewhere", 0, true, true},
		{"nobody", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			img := filepath.Join(t.TempDir(), "mmp.img")
			before := bytes.Clone(image)

			if tc.seq != 0 {
				binary.LittleEndian.PutUint32(before[seqAt:], tc.seq)
			}

			if err := os.WriteFile(img, before, 0o644); err != nil {
				t.Fatal(err)
			}

			stop, stopped := make(chan bool), make(chan bool)

			go func() {
				defer close(stopped)

				f, err := os.OpenFile(img, os.O_WRONLY, 0)

				if err != nil {
					return
				}

				defer f.Close()

				for seq := uint32(1); tc.update; seq++ {
					select {
					case <-stop:
						return
					case <-time.After(time.Second):
						f.WriteAt(binary.LittleEndian.AppendUint32(nil, seq), seqAt)
					}
				}
			}()

			_, se, code := walkerRun(walker, nil, "-v", "-w", img, "walk")

			close(stop)
			<-stopped

			if code != 0 {
				t.Fatalf("e4walk exit %d\n%s", code, tail(se))
			}

			after, err := os.ReadFile(img)

			if err != nil {
				t.Fatal(err)
			}

			if ro := strings.Contains(se, "mounted read-only"); ro != tc.ro {
				t.Fatalf("read-only: %v, want %v\n%s", ro, tc.ro, tail(se))
			}

			if tc.ro {
				if tc.update {
					copy(after[seqAt:seqAt+4], before[seqAt:])
				}

				if !bytes.Equal(before, after) {
					t.Error("the image was written")
				}

				return
			}

			if seq := binary.LittleEndian.Uint32(after[seqAt:]); seq != mmpClean {
				t.Errorf("after unmounting the MMP sequence number is %#x", seq)
			}

			run(t, "e2fsck", "-fn", img)
		})
	}
}
