// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B26",
		Name:    "btrfs-mknod",
		OnlyEnc: "none",
		Run:     testNodes,
		Title: "requests of btrfs receive and of snapshots: a name goes to one of many threads that want it, folders inherit ACLs as others do, " +
			"the driver forgets the files again, what a file is when it's opened by ID, an ACL that is removed and set again is still there after a remount",
	})
}

// nodesTest is the volume used by B26. Problems are collected and all of them are reported at the
// end.
type nodesTest struct {
	c     *harness.Ctx
	v     *harness.Volume
	wrong []string
}

const makeACLsScript = `
$ErrorActionPreference = 'Stop'
mkdir '{{l}}:\acls' | Out-Null
icacls '{{l}}:\acls' /inheritance:r /grant '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-32-545:(CI)RX' '*S-1-5-11:(OI)(IO)R' | Out-Null
if ($LASTEXITCODE) { throw "icacls: $LASTEXITCODE" }
mkdir '{{l}}:\acls\usual' | Out-Null
[IO.File]::WriteAllText('{{l}}:\acls\usual.txt', '')
[IO.File]::WriteAllText('{{l}}:\again.txt', 'an ACL set twice')`

func testNodes(c *harness.Ctx) {
	t := &nodesTest{c: c, v: c.NewVolume(harness.VolumeSpec{ID: "b26", Size: 1024 * mib})}

	c.MustRunPS(renderPS(makeACLsScript, t.v.Letter), time.Minute)
	runTool(c, "mknod", t.v.Path("acls")+" asked d")
	runTool(c, "mknod", t.v.Path("acls")+" asked.txt f")
	runTool(c, "aclagain", t.v.Path("again.txt")+" O:BAG:BAD:P(A;;FA;;;BA)(A;;FA;;;SY)(A;;0x1200a9;;;BG)")

	again := t.readACL("again.txt")

	c.Expect(strings.Contains(again, "D:P") && strings.Contains(again, ";;;BG)"),
		"B26: the ACL isn't the one that was set: %s", again)

	t.tryTool("one name, many threads", "mknods", t.v.Letter+" 5000")

	kinds := makeFilesOfEachKind(c, t.v)

	t.checkACLs(again, "")
	t.v.Remount()
	t.tryTool("opened by ID", "byid", kinds)
	t.checkACLs(again, " after a remount")
	t.tryTool("a name shorter than the padding of the request's structure", "mknod", t.v.Path("acls")+" a f")
	t.refuse(strings.Repeat("n", 256))     // Linux couldn't have names this long
	t.refuse(strings.Repeat("\u20ac", 86)) // short enough for Windows, but 258 bytes in UTF-8

	// do this last, as it used to crash Windows
	c.Logf("B26: %s", strings.TrimSpace(runTool(c, "snapvolume", t.v.Letter)))
	c.Expect(len(t.wrong) == 0, "B26: %s", strings.Join(t.wrong, "\n"))
	t.v.Finish()
}

func (t *nodesTest) tryTool(what, command, args string) {
	out, ok := tryTool(t.c, command, args)

	t.c.Logf("B26, %s: %s", what, out)

	if !ok {
		t.wrong = append(t.wrong, what+": "+out)
	}
}

// refuse makes sure that a file with this name can't be created, not even through our FSCTL.
func (t *nodesTest) refuse(name string) {
	out, ok := tryTool(t.c, "mknod", t.v.Path("acls")+" "+name+" f")

	t.c.Logf("B26, name of %d bytes: %s", len(name), out)

	if ok {
		t.wrong = append(t.wrong, fmt.Sprintf("a file with a name of %d bytes (%.8s) was created", len(name), name))
	}
}

// readACL returns the security descriptor of a file as SDDL.
func (t *nodesTest) readACL(name string) string {
	script := fmt.Sprintf(`(Get-Acl -LiteralPath '%s' -ErrorAction Stop).Sddl`, t.v.Path(name))

	return strings.TrimSpace(t.c.MustRunPS(script, time.Minute))
}

// checkACLs checks that files created through our FSCTLs inherit ACLs in the same way as normal
// ones, and that again.txt has its own ACL.
func (t *nodesTest) checkACLs(again, when string) {
	for _, extension := range []string{"", ".txt"} {
		// the owner can be different, as for received files it's taken from the stream
		_, usual, _ := strings.Cut(t.readACL(`acls\usual`+extension), "D:")
		_, asked, _ := strings.Cut(t.readACL(`acls\asked`+extension), "D:")

		if usual != asked {
			t.wrong = append(t.wrong, fmt.Sprintf("ACLs inherited%s, usual%s and asked%s:\n%s\n%s",
				when, extension, extension, usual, asked))
		}
	}

	now := t.readACL("again.txt")

	if now != again {
		t.wrong = append(t.wrong, fmt.Sprintf("the ACL set again%s:\n%s\nnot\n%s", when, now, again))
	}
}

// makeFilesOfEachKind creates files of each type in a directory, for btrtest byid.
func makeFilesOfEachKind(c *harness.Ctx, v *harness.Volume) string {
	dir := v.Path("kinds")

	c.MustRunPS(renderPS(`mkdir '{{l}}:\kinds', '{{l}}:\kinds\dir' -ErrorAction Stop | Out-Null
[IO.File]::WriteAllText('{{l}}:\kinds\file', 'x')
cmd /c mklink '{{l}}:\kinds\sym' file | Out-Null`, v.Letter), time.Minute)

	for _, node := range []string{"chr c 1 3", "blk b 8 1", "fifo p", "sock s"} {
		runTool(c, "mknod", dir+" "+node)
	}

	return dir
}
