// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B8",
		Name:   "btrfs-known-bugs",
		OnlyFS: "btrfs",
		Run:    knownBugs,
		Title:  "bugs of WinBtrfs that were fixed in the fork: stale data after a file was cut short, writes into a symlink, space leaked by deleted snapshots, a balance during writes",
	})
}

func knownBugs(c *harness.Ctx) {
	staleTail(c)
	leakedSpace(c)
	balanceDuringWrites(c)
}

// staleTail: a file that is cut short and grows again must read as zeros where it grew. And data written to a symlink
// went into the symlink: btrfs check "inline file extent too large" (WinBtrfs' test reparse5; fixed in WinBtrfs: it
// becomes a regular file first); the host's check finds it.
func staleTail(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b8", Size: 200 * mib})

	c.MustRunPS(fmt.Sprintf(`
$f = [IO.File]::Open('%s', 'Create', 'ReadWrite')
$b = New-Object byte[] 20480
for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = 0xAA }
$f.Write($b, 0, $b.Length)
$f.Flush($true)
$f.SetLength(17000)
$f.SetLength(20480)
$f.Close()`, v.Path("tail.bin")), time.Minute)

	btrtest(c, "symwrite", v.Path("sym5"))
	v.Remount()

	out := strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`$b = [IO.File]::ReadAllBytes('%s'); "$($b.Length) $(($b[17000..20479] | Where-Object { $_ }).Count)"`, v.Path("tail.bin")), time.Minute))

	c.Expect(out == "20480 0", "B8: stale data in a file cut short and extended: size and bytes of 3480 not zero: %s", out)
	v.Eject()
	v.LastCheck()
}

// newStressed makes a volume with a subvolume and a folder for snapshots, and has btrtest's stress write to it.
func newStressed(c *harness.Ctx, id, options string) (v *harness.Volume, out string, ok bool) {
	v = c.NewVolume(harness.VolumeSpec{ID: id, Size: 1 << 30})

	btrtest(c, "subvol", v.Letter+`:\ work`)
	c.MustRunPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\snaps | Out-Null`, v.Letter), time.Minute)

	out, ok = tryBtrtest(c, "stress", fmt.Sprintf(`%[1]s:\work %[1]s:\snaps %[2]d %[3]s`, v.Letter, c.Seed, options))

	return
}

// leakedSpace: snapshots deleted while the files are written leaked space - the block groups counted more as used than
// their extents took, about the data of each snapshot (btrfs check: "block group ... used ... but extent items used";
// fixed in WinBtrfs: a shared data ref turned normal stayed in the extent's count).
func leakedSpace(c *harness.Ctx) {
	v, out, ran := newStressed(c, "b8s", "60 wvfs")

	v.Eject()

	ok, check := v.HostCheckResult()

	c.Expect(ok, "B8: space leaked by snapshots deleted during writes (%s): %s; btrtest: %s",
		regexp.MustCompile(`super bytes used \d+ mismatches actual used \d+`).FindString(check), report.Tail(check, 1500),
		report.Head(oneLine(out), 200))

	c.Expect(ran, "B8: snapshots deleted during writes: %s", report.Head(oneLine(out), 300))
	v.Done()
}

// balanceDuringWrites: a balance while files are written, in a subvolume with snapshots: the extent tree's references
// went wrong ("refcount 1, trying to reduce by 2") and the volume turned read-only (fixed in WinBtrfs: the relocated
// extent item counted a shared data ref as 1, and open files were pointed at the new addresses only after the write).
func balanceDuringWrites(c *harness.Ctx) {
	v, out, ran := newStressed(c, "b8b", "60")

	c.Expect(ran, "B8: balance during writes, with snapshots: corrupts: %s", report.Head(oneLine(out), 300))
	v.Eject()

	ok, check := v.HostCheckResult()

	c.Expect(ok, "B8: after a balance during writes, with snapshots: btrfs check: %s", report.Tail(check, 1500))
	v.Done()
}
