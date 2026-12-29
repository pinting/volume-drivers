// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Only Linux can replay fast commits, which contain changes that were acknowledged by fsync after
// the last full commit. If there are any for the transaction that was running at the time of the
// crash, the core recovers the journal in memory only and mounts the volume read-only. This leaves
// the disk for Linux or e2fsck to repair. Fast commits for older transactions are ignored, as Linux
// does.

var (
	commitRE           = regexp.MustCompile(`Found expected sequence (\d+), type 2 \(commit block\)`)
	journalBlocksRE    = regexp.MustCompile(`Total journal blocks:\s+(\d+)`)
	fastCommitLengthRE = regexp.MustCompile(`Fast commit length:\s+(\d+)`)
	lastNumberRE       = regexp.MustCompile(`(\d+)$`)
)

func TestFastCommitPending(t *testing.T) {
	walker := buildWalker(t)
	base := filepath.Join(t.TempDir(), "base.img")

	writeFile(t, base, nil)

	if err := os.Truncate(base, 64<<20); err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("mkfs.ext4", "-q", "-F", "-O", "fast_commit", base).CombinedOutput(); err != nil {
		t.Skipf("mkfs.ext4 without fast_commit: %v\n%s", err, out)
	}

	runEntries(t, walker, base, "create /a 644", "write /a 0 65536 1", "commit", "crash")

	last := findLastCommit(t, base)

	for _, tc := range []struct {
		name     string
		tid      uint32
		readOnly bool
	}{
		{name: "running transaction", tid: last + 1, readOnly: true},
		{name: "stale", tid: last},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := readFile(t, base)
			start, area := findFastCommits(t, base)

			plantFastCommit(content, start, area, tc.tid)
			checkFastCommit(t, walker, content, tc.readOnly)
		})
	}
}

// findLastCommit returns the ID of the last transaction in the journal.
func findLastCommit(t *testing.T, img string) uint32 {
	t.Helper()

	commits := commitRE.FindAllStringSubmatch(runCommand(t, "debugfs", "-R", "logdump", img), -1)

	if commits == nil {
		t.Fatal("no committed transaction in the journal")
	}

	last, _ := strconv.Atoi(commits[len(commits)-1][1])

	return uint32(last)
}

// findFastCommits returns the offsets of the journal's superblock and its area for fast commits.
func findFastCommits(t *testing.T, img string) (int64, int64) {
	t.Helper()

	header := runCommand(t, "dumpe2fs", "-h", img)
	blocks, length := journalBlocksRE.FindStringSubmatch(header), fastCommitLengthRE.FindStringSubmatch(header)

	if blocks == nil || length == nil {
		t.Fatalf("no journal geometry in dumpe2fs -h:\n%s", getTail(header))
	}

	blockCount, _ := strconv.Atoi(blocks[1])
	areaLength, _ := strconv.Atoi(length[1])

	return findJournalBlock(t, img, 0), findJournalBlock(t, img, blockCount-areaLength)
}

// findJournalBlock returns the offset of a block of the journal.
func findJournalBlock(t *testing.T, img string, number int) int64 {
	t.Helper()

	out := strings.TrimSpace(runCommand(t, "debugfs", "-R", fmt.Sprintf("bmap <8> %d", number), img))
	found := lastNumberRE.FindStringSubmatch(out)

	if found == nil {
		t.Fatalf("debugfs bmap <8> %d: %s", number, out)
	}

	block, _ := strconv.ParseInt(found[1], 10, 64)

	return block * 4096
}

// checkFastCommit mounts an image. If there's a pending fast commit it has to be mounted read-only
// without any changes to it. Otherwise the journal has to be recovered on disk.
func checkFastCommit(t *testing.T, walker string, content []byte, readOnly bool) {
	t.Helper()

	img := filepath.Join(t.TempDir(), "fc.img")

	writeFile(t, img, content)

	_, stderr, code := runWalker(walker, nil, "-v", "-w", img, "walk")

	if code != 0 {
		t.Fatalf("e4walk exit %d\n%s", code, getTail(stderr))
	}

	written := !bytes.Equal(readFile(t, img), content)

	if got := strings.Contains(stderr, "mounted read-only"); got != readOnly {
		t.Fatalf("read-only %v, want %v\n%s", got, readOnly, getTail(stderr))
	}

	if !readOnly {
		if !written {
			t.Error("the journal wasn't recovered on the disk")
		}

		checkImage(t, img, "the recovery")

		return
	}

	if written {
		t.Error("the image was written")
	}

	if !strings.Contains(stderr, "fast commits") {
		t.Errorf("the reason doesn't name the fast commits\n%s", getTail(stderr))
	}
}

// plantFastCommit creates the state in which a crash of Linux during fast commits would leave the
// journal. The feature flag for fast commits is set, and there's a fast commit (a head and a tail
// tag) for transaction tid at the start of the area for these.
func plantFastCommit(img []byte, jsb, fc int64, tid uint32) {
	s := img[jsb : jsb+1024]

	binary.BigEndian.PutUint32(s[0x28:], binary.BigEndian.Uint32(s[0x28:])|0x20) // JBD2_FEATURE_INCOMPAT_FAST_COMMIT
	binary.BigEndian.PutUint32(s[0xfc:], 0)
	binary.BigEndian.PutUint32(s[0xfc:], ^crc32.Checksum(s, crc32.MakeTable(crc32.Castagnoli)))

	b := img[fc : fc+4096]

	clear(b)

	le := binary.LittleEndian

	le.PutUint16(b[0:], 9) // EXT4_FC_TAG_HEAD: features, tid
	le.PutUint16(b[2:], 8)
	le.PutUint32(b[8:], tid)
	le.PutUint16(b[12:], 8) // EXT4_FC_TAG_TAIL: tid, crc
	le.PutUint16(b[14:], 8)
	le.PutUint32(b[16:], tid)
	le.PutUint16(b[24:], 7) // EXT4_FC_TAG_PAD for the rest of the block
	le.PutUint16(b[26:], uint16(4096-28))
}
