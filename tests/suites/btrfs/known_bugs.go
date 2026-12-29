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

// checkStaleTail checks that a file which gets truncated and then extended contains zeroes in the
// new part. It also writes data to a symlink, which used to write to the symlink itself, for which
// btrfs check reported "inline file extent too large" (test reparse5 of WinBtrfs). Since this was
// fixed the symlink becomes a regular file first. This is found by the check on the host.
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

// stressVolume creates a volume with a subvolume and a directory for snapshots, and runs btrtest's
// stress test on it. It returns the output and whether this succeeded. We use an NVMe disk, as
// QEMU's USB storage occasionally loses a request with a load like this, regardless of the
// filesystem. Windows then does nothing for 20 s before repeating it. As for all tests, the image
// is in /tmp.
func stressVolume(c *harness.Ctx, id, options string) (*harness.Volume, string, bool) {
	v := c.NewVolume(harness.VolumeSpec{ID: id, Size: 1 << 30, NVMe: true})

	runTool(c, "subvol", v.Letter+`:\ work`)
	c.MustRunPS(renderPS(`New-Item -ItemType Directory {{l}}:\snaps | Out-Null`, v.Letter), time.Minute)

	out, ok := tryTool(c, "stress", fmt.Sprintf(`%s %s %d %s`, v.Path("work"), v.Path("snaps"), c.Seed, options))

	return v, out, ok
}

// checkLeakedSpace deletes snapshots while files are being written. This used to leak space, with
// block groups having a higher usage than the total of their extents, by about the size of each
// snapshot's data (btrfs check: "block group ... used ... but extent items used"). When a shared
// data ref was converted to a normal one it was still included in the extent's reference count.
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

// checkBalanceDuringWrites runs a balance while files are being written in a subvolume with
// snapshots. This used to corrupt the references in the extent tree ("refcount 1, trying to reduce
// by 2"), after which the volume became read-only. When an extent was relocated a shared data ref
// only counted as 1, and open files were only updated with the new addresses after the write.
func checkBalanceDuringWrites(c *harness.Ctx) {
	v, out, ran := stressVolume(c, "b8b", "60")

	c.Expect(ran, "B8: balance during writes, with snapshots: corrupts: %s", report.Head(joinLines(out), 300))
	v.Eject()

	ok, check := v.HostCheckResult()

	c.Expect(ok, "B8: after a balance during writes, with snapshots: btrfs check: %s", report.Tail(check, 1500))
	v.Done()
}
