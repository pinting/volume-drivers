// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

// Fast commits are Linux's alone to replay: a journal that holds fast commits of the
// transaction running at the crash (changes acknowledged to fsync after the last full
// commit) is recovered in memory only and the volume mounted read-only, leaving the disk
// for Linux or e2fsck; stale fast commits, of an older transaction, are ignored as Linux
// ignores them.

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	commitRe   = regexp.MustCompile(`Found expected sequence (\d+), type 2 \(commit block\)`)
	jblocksRe  = regexp.MustCompile(`Total journal blocks:\s+(\d+)`)
	fcLenRe    = regexp.MustCompile(`Fast commit length:\s+(\d+)`)
	bmapNumber = regexp.MustCompile(`^\s*(\d+)\s*$`)
)

func TestFastCommitPending(t *testing.T) {
	walker := e4walk(t)
	dir := t.TempDir()
	base := filepath.Join(dir, "base.img")

	if err := os.WriteFile(base, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(base, 64<<20); err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("mkfs.ext4", "-q", "-F", "-O", "fast_commit", base).CombinedOutput(); err != nil {
		t.Skipf("mkfs.ext4 without fast_commit: %v\n%s", err, out)
	}

	script := filepath.Join(dir, "s.txt")

	os.WriteFile(script, []byte("create /a 644\nwrite /a 0 65536 1\ncommit\ncrash\n"), 0o644)

	if _, se, code := walkerRun(walker, nil, "-w", base, "run", script); code != 0 {
		t.Fatalf("making a journal to recover: exit %d\n%s", code, tail(se))
	}

	m := commitRe.FindAllStringSubmatch(run(t, "debugfs", "-R", "logdump", base), -1)

	if m == nil {
		t.Fatal("no committed transaction in the journal")
	}

	last, _ := strconv.Atoi(m[len(m)-1][1])
	hdr := run(t, "dumpe2fs", "-h", base)
	jm, fm := jblocksRe.FindStringSubmatch(hdr), fcLenRe.FindStringSubmatch(hdr)

	if jm == nil || fm == nil {
		t.Fatalf("no journal geometry in dumpe2fs -h:\n%s", tail(hdr))
	}

	jblocks, _ := strconv.Atoi(jm[1])
	fcLen, _ := strconv.Atoi(fm[1])
	bmap := func(lblk int) int64 {
		out := strings.TrimSpace(run(t, "debugfs", "-R", "bmap <8> "+strconv.Itoa(lblk), base))
		lines := strings.Split(out, "\n")
		bm := bmapNumber.FindStringSubmatch(lines[len(lines)-1])

		if bm == nil {
			t.Fatalf("debugfs bmap <8> %d: %s", lblk, out)
		}

		n, _ := strconv.ParseInt(bm[1], 10, 64)

		return n
	}

	jsb, fc := bmap(0)*4096, bmap(jblocks-fcLen)*4096

	for _, tc := range []struct {
		name string
		tid  uint32
		ro   bool
	}{
		{"running transaction", uint32(last + 1), true},
		{"stale", uint32(last), false},
	} {
		img := filepath.Join(dir, "fc.img")
		data, err := os.ReadFile(base)

		if err != nil {
			t.Fatal(err)
		}

		plantFastCommit(data, jsb, fc, tc.tid)
		os.WriteFile(img, data, 0o644)

		_, se, code := walkerRun(walker, nil, "-v", "-w", img, "walk")

		if code != 0 {
			t.Fatalf("%s: e4walk exit %d\n%s", tc.name, code, tail(se))
		}

		after, _ := os.ReadFile(img)
		ro := strings.Contains(se, "mounted read-only")

		switch {
		case ro != tc.ro:
			t.Errorf("%s: read-only %v, want %v\n%s", tc.name, ro, tc.ro, tail(se))
		case tc.ro && !bytes.Equal(after, data):
			t.Errorf("%s: the image was written", tc.name)
		case tc.ro && !strings.Contains(se, "fast commits"):
			t.Errorf("%s: the reason doesn't name the fast commits\n%s", tc.name, tail(se))
		case !tc.ro && bytes.Equal(after, data):
			t.Errorf("%s: the journal wasn't recovered on the disk", tc.name)
		case !tc.ro:
			run(t, "e2fsck", "-fn", img)
		}
	}
}

// plantFastCommit leaves what a Linux crash during fast commits leaves: the journal's
// fast-commit feature set, and a fast commit (a head and a tail tag) of transaction tid at
// the start of the fast-commit area.
func plantFastCommit(img []byte, jsb, fc int64, tid uint32) {
	s := img[jsb : jsb+1024]

	binary.BigEndian.PutUint32(s[0x28:], binary.BigEndian.Uint32(s[0x28:])|0x20) // JBD2_FEATURE_INCOMPAT_FAST_COMMIT
	binary.BigEndian.PutUint32(s[0xfc:], 0)
	binary.BigEndian.PutUint32(s[0xfc:], ^crc32.Checksum(s, crc32.MakeTable(crc32.Castagnoli)))

	b := img[fc : fc+4096]

	for i := range b {
		b[i] = 0
	}

	le := binary.LittleEndian

	le.PutUint16(b[0:], 9) // EXT4_FC_TAG_HEAD: features, tid
	le.PutUint16(b[2:], 8)
	le.PutUint32(b[8:], tid)
	le.PutUint16(b[12:], 8) // EXT4_FC_TAG_TAIL: tid, crc
	le.PutUint16(b[14:], 8)
	le.PutUint32(b[16:], tid)
	le.PutUint16(b[24:], 7) // EXT4_FC_TAG_PAD: the rest of the block
	le.PutUint16(b[26:], uint16(4096-28))
}
