// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"volume-drivers.test/internal/targets/fs/ext4img"
)

// adjustments are what the source tree of a profile cannot say of its image.
var adjustments = map[string]func(t *testing.T, img string, want ext4img.Tree){
	"timestamps-devices": func(t *testing.T, img string, want ext4img.Tree) {
		want["a.txt"].Mtime, want["a.txt"].Nsec = 1<<31, 1                             // epoch bits 01, nsec 1
		want["tiny"].Mtime, want["tiny"].Nsec = -1, 0                                  // 1969
		want["empty"].Mtime, want["empty"].Nsec = 0x7fffffff+3<<32, 999999999          // 2446, max nsec
		want["null"] = &ext4img.Entry{Typ: 'c', Content: "1,3", Xattrs: "-", Nsec: -1} // perms etc. from debugfs
		want["sda"] = &ext4img.Entry{Typ: 'b', Content: "8,0", Xattrs: "-", Nsec: -1}
		want["bigdev"] = &ext4img.Entry{Typ: 'c', Content: "300,1000", Xattrs: "-", Nsec: -1}
	},
}

var checks = map[string]func(t *testing.T, walker, img string){
	"default":         checkNotData,
	"htree-1k":        checkHtreeDepth("/long", 1),
	"htree-4k":        checkHtreeDepth("/long", 0),
	"casefold":        checkCasefold,
	"casefold-strict": checkCasefold,
	"journal-replay":  checkJournalReplay,
}

// checkNotData reads fast symlinks, FIFOs and devices as file data: the core must refuse
// (their i_block holds a target or a device number, not a block map) without reporting
// corruption.
func checkNotData(t *testing.T, walker, img string) {
	for _, p := range []string{"/short", "/fifo"} {
		out, err := exec.Command(walker, img, "cat", p).CombinedOutput()

		if err == nil && p == "/short" { // a FIFO has no data: size 0 reads nothing
			t.Errorf("reading %s as data succeeded: %q", p, out)
		}

		if strings.Contains(string(out), "corrupt") {
			t.Errorf("reading %s as data reports corruption:\n%s", p, out)
		}
	}
}

func checkHtreeDepth(dir string, levels int) func(t *testing.T, walker, img string) {
	return func(t *testing.T, walker, img string) {
		out := runCommand(t, "debugfs", "-R", "htree "+dir, img)
		want := fmt.Sprintf("Indirect levels: %d", levels)

		if !strings.Contains(out, want) {
			t.Errorf("%s isn't an htree with %d index levels:\n%s", dir, levels, getTail(out[:min(len(out), 600)]))
		}
	}
}

func checkCasefold(t *testing.T, walker, img string) {
	for _, q := range []struct{ path, want string }{
		{"/cf/hello.TXT", "Hello.txt"},
		{"/cf/HELLO.TXT", "Hello.txt"},
		{"/cf/strasse", "STRASSE"},
		{"/cf/école", "ÉCOLE"},
		{"/cf/mixed_case_123", "Mixed_Case_123"},
	} {
		got := strings.TrimSpace(runCommand(t, walker, img, "lookup", q.path))
		exact := strings.TrimSpace(runCommand(t, walker, img, "lookup", "/cf/"+q.want))

		if got == "ENOENT" || got != exact {
			t.Errorf("casefolded lookup %s: %s, want %s (%s)", q.path, got, exact, q.want)
		}
	}

	// outside the casefolded directory lookups stay exact
	if got := strings.TrimSpace(runCommand(t, walker, img, "lookup", "/A.TXT")); got != "ENOENT" {
		t.Errorf("lookup /A.TXT outside the casefolded directory: %s", got)
	}
}

// checkJournalReplay logs a transaction with debugfs that replaces a.txt's data block
// and the block of a.txt's inode (so its size changes); the core must replay it into
// memory (read-only) and show the new contents; e2fsck's replay must agree.
func checkJournalReplay(t *testing.T, walker, img string) {
	if err := ext4img.MakeJournalDirty(img); err != nil {
		t.Fatal(err)
	}

	got := runCommand(t, walker, img, "cat", "/a.txt")

	if got != "JJJJJJ" { // a.txt is 6 bytes
		t.Errorf("a.txt after replay into memory: %q", got)
	}

	cp := img + ".fsck"

	copyFile(t, img, cp)
	exec.Command("e2fsck", "-fy", cp).Run()

	if got := runCommand(t, "debugfs", "-R", "cat /a.txt", cp); !strings.Contains(got, "JJJJJJ") {
		t.Errorf("e2fsck's replay gives %q", got)
	}

	// the image wasn't written: still needs recovery
	if !strings.Contains(runCommand(t, "dumpe2fs", "-h", img), "needs_recovery") {
		t.Error("the read-only mount wrote the image")
	}
}
