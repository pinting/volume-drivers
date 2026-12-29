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

// mmpCase is the state of a volume's multiple mount protection when it gets mounted.
type mmpCase struct {
	name     string
	sequence uint32 // 0 means as left by the crash
	updated  bool   // another system is still updating it
	readOnly bool
}

// TestMMPJournal mounts a volume with a journal that needs recovery, which is what a volume that's
// mounted elsewhere looks like. If multiple mount protection finds another user nothing may be
// written. Otherwise the journal has to be recovered, and the volume has to be marked as unused at
// the end.
func TestMMPJournal(t *testing.T) {
	t.Parallel()

	walker := buildWalker(t)
	base := createImage(t, "32M", "-b", "4096", "-J", "size=4", "-O", "mmp,^metadata_csum,^fast_commit")

	runEntries(t, walker, base, "create /a 644", "write /a 0 65536 1", "commit", "crash")

	content := readFile(t, base)
	at := findMMPSequence(t, base)
	sequence := binary.LittleEndian.Uint32(content[at:])

	if sequence == mmpClean || sequence == mmpFsck {
		t.Fatalf("after a crash the MMP sequence number is %#x", sequence)
	}

	for _, tc := range []mmpCase{
		{name: "e2fsck", sequence: mmpFsck, readOnly: true},
		{name: "mounted elsewhere", updated: true, readOnly: true},
		{name: "nobody"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.check(t, walker, bytes.Clone(content), at)
		})
	}
}

// findMMPSequence returns the offset of the sequence number in the MMP block.
func findMMPSequence(t *testing.T, img string) int64 {
	t.Helper()

	found := regexp.MustCompile(`MMP block number:\s+(\d+)`).FindStringSubmatch(runCommand(t, "dumpe2fs", "-h", img))

	if found == nil {
		t.Fatal("no MMP block in dumpe2fs -h")
	}

	block, _ := strconv.ParseInt(found[1], 10, 64)

	return block*4096 + 4
}

func (tc mmpCase) check(t *testing.T, walker string, before []byte, at int64) {
	img := filepath.Join(t.TempDir(), "mmp.img")

	if tc.sequence != 0 {
		binary.LittleEndian.PutUint32(before[at:], tc.sequence)
	}

	writeFile(t, img, before)

	stop := func() {}

	if tc.updated {
		stop = updateMMP(t, img, at)
	}

	_, stderr, code := runWalker(walker, nil, "-v", "-w", img, "walk")

	stop()

	if code != 0 {
		t.Fatalf("e4walk exit %d\n%s", code, getTail(stderr))
	}

	if got := strings.Contains(stderr, "mounted read-only"); got != tc.readOnly {
		t.Fatalf("read-only: %v, want %v\n%s", got, tc.readOnly, getTail(stderr))
	}

	after := readFile(t, img)

	if tc.updated {
		copy(after[at:at+4], before[at:])
	}

	if tc.readOnly {
		if !bytes.Equal(before, after) {
			t.Error("the image was written")
		}

		return
	}

	sequence := binary.LittleEndian.Uint32(after[at:])

	if sequence != mmpClean {
		t.Errorf("after unmounting the MMP sequence number is %#x", sequence)
	}

	checkImage(t, img, "the mount")
}

// updateMMP simulates another system that has the volume mounted, until the function that it
// returns is called.
func updateMMP(t *testing.T, img string, at int64) func() {
	t.Helper()

	file, err := os.OpenFile(img, os.O_WRONLY, 0)

	if err != nil {
		t.Fatal(err)
	}

	stop, stopped := make(chan struct{}), make(chan struct{})

	go func() {
		defer close(stopped)
		defer file.Close()

		for sequence := uint32(1); ; sequence++ {
			select {
			case <-stop:
				return
			case <-time.After(time.Second):
				file.WriteAt(binary.LittleEndian.AppendUint32(nil, sequence), at)
			}
		}
	}()

	return func() {
		close(stop)
		<-stopped
	}
}
