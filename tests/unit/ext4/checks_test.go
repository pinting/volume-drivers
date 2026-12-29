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

// adjustments contains the differences between a profile's image and its source tree.
var adjustments = map[string]func(t *testing.T, img string, want ext4img.Tree){
	"timestamps-devices": func(t *testing.T, img string, want ext4img.Tree) {
		want["a.txt"].Mtime, want["a.txt"].Nsec = 1<<31, 1                             // epoch bits are 01, 1 ns
		want["tiny"].Mtime, want["tiny"].Nsec = -1, 0                                  // 1969
		want["empty"].Mtime, want["empty"].Nsec = 0x7fffffff+3<<32, 999999999          // 2446, maximum number of nanoseconds
		want["null"] = &ext4img.Entry{Typ: 'c', Content: "1,3", Xattrs: "-", Nsec: -1} // permissions etc. are from debugfs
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

// checkNotData tries to read fast symlinks, FIFOs and devices as if they were normal files. Their
// i_block contains a target or device number rather than a block map, so the core has to refuse
// this without reporting corruption.
func checkNotData(t *testing.T, walker, img string) {
	for _, p := range []string{"/short", "/fifo"} {
		out, err := exec.Command(walker, img, "cat", p).CombinedOutput()

		if err == nil && p == "/short" { // a FIFO has a size of 0, so reading returns nothing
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

	// Lookups outside of the casefolded directory are still case-sensitive.
	if got := strings.TrimSpace(runCommand(t, walker, img, "lookup", "/A.TXT")); got != "ENOENT" {
		t.Errorf("lookup /A.TXT outside the casefolded directory: %s", got)
	}
}

// checkJournalReplay uses debugfs to add a transaction to the journal. This replaces the data block
// of a.txt and the block with its inode, which changes the size. The core has to replay it in
// memory (read-only) and return the new contents, and e2fsck's replay has to have the same result.
func checkJournalReplay(t *testing.T, walker, img string) {
	if err := ext4img.MakeJournalDirty(img); err != nil {
		t.Fatal(err)
	}

	got := runCommand(t, walker, img, "cat", "/a.txt")

	if got != "JJJJJJ" { // the size of a.txt is 6 bytes
		t.Errorf("a.txt after replay into memory: %q", got)
	}

	cp := img + ".fsck"

	copyFile(t, img, cp)
	exec.Command("e2fsck", "-fy", cp).Run()

	if got := runCommand(t, "debugfs", "-R", "cat /a.txt", cp); !strings.Contains(got, "JJJJJJ") {
		t.Errorf("e2fsck's replay gives %q", got)
	}

	// Nothing has been written to the image, so it should still need recovery.
	if !strings.Contains(runCommand(t, "dumpe2fs", "-h", img), "needs_recovery") {
		t.Error("the read-only mount wrote the image")
	}
}
