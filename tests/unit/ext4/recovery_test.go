// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

// Journals no working system leaves but a damaged or a very old one can: the core has to come
// to an end with them, and to lose nothing.

import (
	"encoding/binary"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// jcrc is jbd2's CRC-32C: no inversions, seed first.
func jcrc(seed uint32, b []byte) uint32 {
	return ^crc32.Update(^seed, castagnoli, b)
}

var extentRe = regexp.MustCompile(`\((\d+)(?:-(\d+))?\):(\d+)`)

// journalBlocks gives where each block of the journal of img (4 KiB blocks) is, in bytes.
func journalBlocks(t *testing.T, img string) []int64 {
	t.Helper()

	m := jblocksRe.FindStringSubmatch(run(t, "dumpe2fs", "-h", img))

	if m == nil {
		t.Fatal("no journal")
	}

	n, _ := strconv.Atoi(m[1])
	at := make([]int64, n)
	stat := run(t, "debugfs", "-R", "stat <8>", img)

	for _, e := range extentRe.FindAllStringSubmatch(stat, -1) {
		first, _ := strconv.Atoi(e[1])
		last := first

		if e[2] != "" {
			last, _ = strconv.Atoi(e[2])
		}

		blk, _ := strconv.ParseInt(e[3], 10, 64)

		for b := first; b <= last && b < n; b++ {
			at[b] = (blk + int64(b-first)) * 4096
		}
	}

	for b, a := range at {
		if a == 0 {
			t.Fatalf("block %d of the journal isn't mapped:\n%s", b, stat)
		}
	}

	return at
}

// journalImage makes a small volume with a journal and, unless script is empty, runs it.
func journalImage(t *testing.T, walker, img, script string) {
	t.Helper()
	os.Remove(img)
	run(t, "mkfs.ext4", "-q", "-F", "-b", "4096", "-J", "size=4", "-O", "^fast_commit,metadata_csum,64bit", img, "64M")

	if script != "" {
		runScript(t, walker, img, script)
	}
}

func runScript(t *testing.T, walker, img, script string) string {
	t.Helper()

	f := img + ".script"

	if err := os.WriteFile(f, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := walkerRun(walker, nil, "-w", img, "run", f)

	if code != 0 {
		t.Fatalf("script: exit %d\n%s", code, tail(stderr))
	}

	return stdout + stderr
}

// setSequence makes the (empty) journal's next transaction tid.
func setSequence(t *testing.T, img string, jsb int64, tid uint32) {
	t.Helper()

	f, err := os.OpenFile(img, os.O_RDWR, 0)

	if err != nil {
		t.Fatal(err)
	}

	defer f.Close()

	s := make([]byte, 1024)

	if _, err := f.ReadAt(s, jsb); err != nil {
		t.Fatal(err)
	}

	if binary.BigEndian.Uint32(s[0x1c:]) != 0 {
		t.Fatal("the journal isn't empty")
	}

	binary.BigEndian.PutUint32(s[0x18:], tid)
	binary.BigEndian.PutUint32(s[0xfc:], 0)

	if s[0x2b]&0x18 != 0 { // checksum v2 or v3
		binary.BigEndian.PutUint32(s[0xfc:], jcrc(^uint32(0), s))
	}

	if _, err := f.WriteAt(s, jsb); err != nil {
		t.Fatal(err)
	}
}

// TestSequenceWrap commits over the end of the journal's 32-bit transaction numbers: number 0
// must not be taken for "in no transaction", whose blocks are never written.
func TestSequenceWrap(t *testing.T) {
	walker := e4walk(t)
	dir := t.TempDir()

	for back := uint32(0); back < 6; back++ {
		for _, crash := range []bool{false, true} {
			img := filepath.Join(dir, "fs.img")

			journalImage(t, walker, img, "")
			setSequence(t, img, journalBlocks(t, img)[0], ^uint32(0)-back)

			var sc strings.Builder

			for i := 0; i < 8; i++ {
				d := strconv.Itoa(i)

				sc.WriteString("mkdir d" + d + " 755\ncreate d" + d + "/f 644\nwrite d" + d + "/f 0 9000 " + strconv.Itoa(i+1) + "\ncommit\n")
			}

			if crash {
				sc.WriteString("crash\n")
			}

			runScript(t, walker, img, sc.String())

			if crash {
				run(t, walker, "-w", img, "walk") // recovers the journal
			}

			fsck(t, img, "after the sequence wrapped")

			got := walkImage(t, walker, 512, img)

			for i := 0; i < 8; i++ {
				if e := got["d"+strconv.Itoa(i)+"/f"]; e == nil || e.Size != 9000 {
					t.Fatalf("%d before the wrap, crash %v: d%d/f is lost: %+v", back, crash, i, e)
				}
			}
		}
	}
}

// TestEndlessLog mounts a journal full of descriptors of one transaction, with no commit
// anywhere: reading it goes round and round unless something counts.
func TestEndlessLog(t *testing.T) {
	walker := e4walk(t)
	img := filepath.Join(t.TempDir(), "fs.img")

	journalImage(t, walker, img, "create a 644\nwrite a 0 5000 1\ncommit\ncrash\n")

	blocks := journalBlocks(t, img)
	data, err := os.ReadFile(img)

	if err != nil {
		t.Fatal(err)
	}

	be := binary.BigEndian
	jsb := data[blocks[0] : blocks[0]+1024]
	tid := be.Uint32(jsb[0x18:])
	seed := jcrc(^uint32(0), jsb[0x30:0x40])
	desc := make([]byte, 4096)

	be.PutUint32(desc[0:], 0xc03b3998)
	be.PutUint32(desc[4:], 1) // a descriptor
	be.PutUint32(desc[8:], tid)
	be.PutUint32(desc[12:], 1000)
	be.PutUint32(desc[16:], 2|8) // same UUID, the last tag
	be.PutUint32(desc[4092:], jcrc(seed, desc))

	for _, at := range blocks[1:] {
		copy(data[at:], desc)
	}

	if err := os.WriteFile(img, data, 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(walker, "-w", img, "walk")
	timer := time.AfterFunc(time.Minute, func() { cmd.Process.Kill() })
	out, err := cmd.CombinedOutput()

	if !timer.Stop() {
		t.Fatal("reading the log doesn't end")
	}

	if err != nil {
		t.Fatalf("%v\n%s", err, tail(string(out)))
	}
}
