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
	harness.Register(harness.Test{
		ID:      "B26",
		Name:    "btrfs-mknod",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     nodes,
		Title: "requests of btrfs receive and of snapshots: a name goes to one of many threads that want it, folders inherit ACLs as others do, " +
			"the driver forgets the files again, what a file is when it's opened by ID, an ACL that is removed and set again is still there after a remount",
	})
}

func nodes(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b26", Size: 1024 * mib})
	sddl := func(rel string) string {
		return strings.TrimSpace(c.MustPS(fmt.Sprintf(`(Get-Acl -LiteralPath '%s' -ErrorAction Stop).Sddl`, v.Path(rel)), time.Minute))
	}

	c.MustPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
mkdir '%[1]s' | Out-Null
icacls '%[1]s' /inheritance:r /grant '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-32-545:(CI)RX' '*S-1-5-11:(OI)(IO)R' | Out-Null
if ($LASTEXITCODE) { throw "icacls: $LASTEXITCODE" }
mkdir '%[1]s\usual' | Out-Null
[IO.File]::WriteAllText('%[1]s\usual.txt', '')
[IO.File]::WriteAllText('%[2]s', 'an ACL set twice')`, v.Path("acls"), v.Path("again.txt")), time.Minute)
	btrtest(c, "mknod", v.Path("acls")+" asked d")
	btrtest(c, "mknod", v.Path("acls")+" asked.txt f")
	btrtest(c, "aclagain", v.Path("again.txt")+" O:BAG:BAD:P(A;;FA;;;BA)(A;;FA;;;SY)(A;;0x1200a9;;;BG)")
	again := sddl("again.txt")
	c.Expect(strings.Contains(again, "D:P") && strings.Contains(again, ";;;BG)"), "B26: the ACL isn't the one that was set: %s", again)

	var wrong []string // (each is a fault of its own: all of them are told)
	out := c.PS(fmt.Sprintf(`cmd /c "%s mknods %s 5000 2>&1"`, c.Tool("btrtest.exe"), v.Letter), 20*time.Minute).Stdout
	c.Logf("B26: %s", strings.TrimSpace(out))
	if !strings.Contains(out, "MKNODS_OK") {
		wrong = append(wrong, strings.TrimSpace(out))
	}
	kinds := filesOfEachKind(c, v)
	for _, when := range []string{"", " after a remount"} {
		if when != "" {
			v.Remount()
			if out := c.PS(fmt.Sprintf(`cmd /c "%s byid %s 2>&1"`, c.Tool("btrtest.exe"), kinds), time.Minute).Stdout; !strings.Contains(out, "BYID_OK") {
				wrong = append(wrong, "opened by ID: "+strings.TrimSpace(out))
			}
		}
		for _, ext := range []string{"", ".txt"} {
			// (the owner may differ: the stream gives it to a received file)
			_, usual, _ := strings.Cut(sddl(`acls\usual`+ext), "D:")
			_, asked, _ := strings.Cut(sddl(`acls\asked`+ext), "D:")
			if usual != asked {
				wrong = append(wrong, fmt.Sprintf("ACLs inherited%s, usual%s and asked%s:\n%s\n%s", when, ext, ext, usual, asked))
			}
		}
		if now := sddl("again.txt"); now != again {
			wrong = append(wrong, fmt.Sprintf("the ACL set again%s:\n%s\nnot\n%s", when, now, again))
		}
	}
	// a name shorter than the padding of the request's structure
	if out := c.PS(fmt.Sprintf(`cmd /c "%s mknod %s a f 2>&1"`, c.Tool("btrtest.exe"), v.Path("acls")), time.Minute).Stdout; !strings.Contains(out, "MKNOD_OK") {
		wrong = append(wrong, "a file called a: "+strings.TrimSpace(out))
	}
	// last: it crashed Windows
	c.Logf("B26: %s", strings.TrimSpace(btrtest(c, "snapvolume", v.Letter)))
	c.Expect(len(wrong) == 0, "B26: %s", strings.Join(wrong, "\n"))
	v.Finish()
}

// filesOfEachKind makes them in a folder, for btrtest byid.
func filesOfEachKind(c *harness.Ctx, v *harness.Volume) string {
	dir := v.Path("kinds")
	c.MustPS(fmt.Sprintf(`mkdir '%[1]s','%[1]s\dir' -ErrorAction Stop | Out-Null
[IO.File]::WriteAllText('%[1]s\file', 'x'); cmd /c mklink '%[1]s\sym' file | Out-Null`, dir), time.Minute)
	for _, node := range []string{"chr c 1 3", "blk b 8 1", "fifo p", "sock s"} {
		btrtest(c, "mknod", dir+" "+node)
	}
	return dir
}
