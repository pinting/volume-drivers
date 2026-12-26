// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "B8",
		Name:  "btrfs-known-bugs",
		Run:   testKnownBugs,
		Title: "bugs of WinBtrfs that were fixed in the fork: stale data after a file was cut short, writes into a symlink, space leaked by deleted snapshots, a balance during writes",
	})
}

func testKnownBugs(c *harness.Ctx) {
	checkStaleTail(c)
	checkLeakedSpace(c)
	checkBalanceDuringWrites(c)
}

const cutAndGrowScript = `
$f = [IO.File]::Open('{{l}}:\tail.bin', 'Create', 'ReadWrite')
$b = New-Object byte[] 20480
for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = 0xAA }
$f.Write($b, 0, $b.Length)
$f.Flush($true)
$f.SetLength(17000)
$f.SetLength(20480)
$f.Close()`

// checkStaleTail: a file that is cut short and grows again must read as zeros where it grew. And data written to a
// symlink went into the symlink: btrfs check "inline file extent too large" (WinBtrfs' test reparse5; fixed in
// WinBtrfs: it becomes a regular file first); the host's check finds it.
func checkStaleTail(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b8", Size: 200 * mib})

	c.MustRunPS(renderPS(cutAndGrowScript, v.Letter), time.Minute)
	runTool(c, "symwrite", v.Path("sym5"))
	v.Remount()

	out := strings.TrimSpace(c.MustRunPS(renderPS(`$b = [IO.File]::ReadAllBytes('{{l}}:\tail.bin')
"$($b.Length) $(($b[17000..20479] | Where-Object { $_ }).Count)"`, v.Letter), time.Minute))

	c.Expect(out == "20480 0",
		"B8: stale data in a file cut short and extended: size and bytes of 3480 not zero: %s", out)

	v.Eject()
	v.LastCheck()
}

// stressVolume makes a volume with a subvolume and a folder for snapshots, and has btrtest's stress write to it. It
// returns what that printed and whether it succeeded. QEMU shows Windows an NVMe disk (its image is in /tmp, as all are):
// its USB storage loses a request now and then under this load, whatever the file system, and Windows repeats it after
// 20 s in which nothing happens.
func stressVolume(c *harness.Ctx, id, options string) (*harness.Volume, string, bool) {
	v := c.NewVolume(harness.VolumeSpec{ID: id, Size: 1 << 30, NVMe: true})

	runTool(c, "subvol", v.Letter+`:\ work`)
	c.MustRunPS(renderPS(`New-Item -ItemType Directory {{l}}:\snaps | Out-Null`, v.Letter), time.Minute)

	out, ok := tryTool(c, "stress", fmt.Sprintf(`%s %s %d %s`, v.Path("work"), v.Path("snaps"), c.Seed, options))

	return v, out, ok
}

// checkLeakedSpace: snapshots deleted while the files are written leaked space - the block groups counted more as used
// than their extents took, about the data of each snapshot (btrfs check: "block group ... used ... but extent items
// used"; fixed in WinBtrfs: a shared data ref turned normal stayed in the extent's count).
func checkLeakedSpace(c *harness.Ctx) {
	v, out, ran := stressVolume(c, "b8s", "60 wvfs")

	v.Eject()

	ok, check := v.HostCheckResult()
	out = report.Head(joinLines(out), 300)

	c.Expect(ok, "B8: space leaked by snapshots deleted during writes (%s): %s; btrtest: %s",
		findField(check, `(super bytes used \d+ mismatches actual used \d+)`), report.Tail(check, 1500), out)

	c.Expect(ran, "B8: snapshots deleted during writes: %s", out)
	v.Done()
}

// checkBalanceDuringWrites: a balance while files are written, in a subvolume with snapshots: the extent tree's
// references went wrong ("refcount 1, trying to reduce by 2") and the volume turned read-only (fixed in WinBtrfs: the
// relocated extent item counted a shared data ref as 1, and open files were pointed at the new addresses only after the
// write).
func checkBalanceDuringWrites(c *harness.Ctx) {
	v, out, ran := stressVolume(c, "b8b", "60")

	c.Expect(ran, "B8: balance during writes, with snapshots: corrupts: %s", report.Head(joinLines(out), 300))
	v.Eject()

	ok, check := v.HostCheckResult()

	c.Expect(ok, "B8: after a balance during writes, with snapshots: btrfs check: %s", report.Tail(check, 1500))
	v.Done()
}
