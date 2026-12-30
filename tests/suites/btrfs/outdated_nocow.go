// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B50",
		Name:    "btrfs-outdated-nocow",
		OnlyEnc: "none",
		Run:     testOutdatedNoCOW,
		Title: "a file without checksums is overwritten while a disk of the RAID volume is missing: what that disk has of it is old, " +
			"and doesn't get read when the disk is back; files that were flushed without it aren't lost",
	})
}

// overwriteAllScript overwrites a file in place, past the cache.
const overwriteAllScript = `
$ErrorActionPreference = 'Stop'
$b = New-Object byte[] 1MB
for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = {{value}} }
$f = New-Object IO.FileStream('{{l}}:\nocow.bin', [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite,
    [IO.FileShare]::ReadWrite, 4096, [IO.FileOptions]0x20000000)
for ($i = 0; $i -lt 32; $i++) { $f.Write($b, 0, $b.Length) }
$f.Flush($true)
$f.Close()`

// countOldScript reads the file past the cache, and prints how many of its pieces don't have the value.
const countOldScript = `
$ErrorActionPreference = 'Stop'
$b = New-Object byte[] 64KB
$old = 0
for ($k = 0; $k -lt 4; $k++) {
    $f = New-Object IO.FileStream('{{l}}:\nocow.bin', [IO.FileMode]::Open, [IO.FileAccess]::Read,
        [IO.FileShare]::ReadWrite, 4096, [IO.FileOptions]0x20000000)
    for ($i = 0; $i -lt 512; $i++) {
        if ($f.Read($b, 0, $b.Length) -ne $b.Length) { throw 'the file is too short' }
        if ($b[0] -ne {{value}} -or $b[65535] -ne {{value}}) { $old++ }
    }
    $f.Close()
}
"OLD $old"`

// testOutdatedNoCOW only uses profiles with whole copies. With RAID5 and RAID6 nothing tells which of
// the disks is right.
func testOutdatedNoCOW(c *harness.Ctx) {
	for _, r := range []raid{{profile: "raid1", disks: 2}, {profile: "raid10", disks: 4}} {
		a := newDegradedArray(c, r)
		all, others := []int{0, 1}, []int{1}

		if r.disks == 4 {
			all, others = []int{0, 1, 2, 3}, []int{1, 2, 3}
		}

		a.attach(all...)
		a.mount(0)
		c.MustRunPS(renderPS(`[IO.File]::Create('{{l}}:\nocow.bin').Close()`, a.letter), time.Minute)

		out := c.MustRunPS(renderPS(`& '{{tool}}' nocow '{{l}}:\nocow.bin'`, a.letter, "tool", c.Tool("btrtest.exe")), time.Minute)
		c.Expect(strings.Contains(out, "NOCOW_OK"), "B50 %s: %s", a.profile, out)

		a.overwriteAll(0x11)
		a.eject()

		// missing when the volume is mounted
		a.allowDegraded(1)
		a.attach(others...)
		a.mount(1)
		a.waitMissing(1, "without a disk")
		a.overwriteAll(0x22)
		a.eject()
		a.allowDegraded(0) // otherwise the outdated disk could get mounted on its own
		a.attach(all...)
		a.mount(0)
		a.waitMissing(0, "with the disk back")
		a.checkNoOld(0x22, "after mounting with the disk back")
		a.overwriteAll(0x33)
		a.remount()
		a.checkNoOld(0x33, "overwritten with all disks")
		a.checkFlushed(all)

		// pulled out while the volume is mounted
		c.Detach(a.getDiskID(0))

		a.numbers[0] = -1

		a.waitMissing(1, "a disk pulled out")
		a.overwriteAll(0x44)
		a.attach(0)
		a.waitMissing(0, "a disk plugged in again")
		a.checkNoOld(0x44, "after plugging the disk in again")
		a.remount()
		a.checkNoOld(0x44, "after mounting again")
		a.allowDegraded(0)
		c.Logf("B50 %s: %s", a.profile, getLastLines(runTool(c, "scrub", a.letter), 2)) // the metadata has checksums
		checkClean(c, a.letter, a.profile+", after a scrub")
		a.checkNoOld(0x44, "after a scrub")
		a.eject()
	}
}

// checkFlushed pulls out the first disk right after a commit, then flushes a file, and pulls out the other
// disks. The file has to be there when all of them are back, although the first one has never heard of it,
// and gets attached first.
func (a *degradedArray) checkFlushed(all []int) {
	const script = `
$f = [IO.File]::Open('{{l}}:\flushed.txt', [IO.FileMode]::OpenOrCreate)
$f.Write([Text.Encoding]::ASCII.GetBytes('{{text}}'), 0, 8)
$f.Flush($true)
$f.Close()`

	a.allowDegraded(1) // takes effect with the next mount
	a.remount()
	a.c.MustRunPS(renderPS(script+"\n{{flush}}", a.letter, "text", "too old."), time.Minute)
	a.c.Detach(a.getDiskID(0))

	a.numbers[0] = -1

	a.waitMissing(1, "a disk pulled out before a power cut")
	a.c.MustRunPS(renderPS(script, a.letter, "text", "flushed."), time.Minute)
	a.detachAll()
	a.allowDegraded(0)
	a.attach(all...)
	a.mount(0)
	a.waitMissing(0, "with all disks after a power cut")

	out := a.c.RunPS(renderPS(`[IO.File]::ReadAllText('{{l}}:\flushed.txt')`, a.letter), time.Minute).Stdout

	a.c.Logf("B50 %s, flushed without the first disk: %s", a.profile, strings.TrimSpace(out))
	a.c.Expect(strings.TrimSpace(out) == "flushed.", "B50 %s: what was flushed without the first disk is lost: %s", a.profile, out)
	a.allowDegraded(1)
	a.remount()
}

func (a *degradedArray) overwriteAll(value int) {
	a.c.MustRunPS(renderPS(overwriteAllScript, a.letter, "value", value), 5*time.Minute)
}

func (a *degradedArray) checkNoOld(value int, when string) {
	out := strings.TrimSpace(a.c.MustRunPS(renderPS(countOldScript, a.letter, "value", value), 5*time.Minute))

	a.c.Logf("B50 %s, %s: %s of 2048", a.profile, when, out)
	a.c.Expect(out == "OLD 0", "B50 %s, %s: old data was read: %s", a.profile, when, out)
}
