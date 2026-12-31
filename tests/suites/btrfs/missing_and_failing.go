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
		ID:      "B56",
		Name:    "btrfs-missing-and-failing",
		OnlyEnc: "none",
		Run:     testMissingAndFailing,
		Title: "RAID5 and RAID6 with one disk missing and so many others refusing writes that parity can't make up for it: " +
			"saving a file has to fail",
	})
}

const saveScript = `
$b = New-Object byte[] {{size}}
(New-Object Random {{seed}}).NextBytes($b)
try {
    $f = [IO.File]::Open('{{l}}:\{{name}}', 'Create', 'Write')
    try { $f.Write($b, 0, $b.Length); $f.Flush($true); 'SAVED' } finally { $f.Dispose() }
} catch { 'REFUSED ' + $_.Exception.Message }`

func testMissingAndFailing(c *harness.Ctx) {
	for _, r := range redundant {
		if r.profile == "raid5" || r.profile == "raid6" {
			checkMissingAndFailing(c, r)
		}
	}
}

func checkMissingAndFailing(c *harness.Ctx, r raid) {
	a := newDegradedArray(c, raid{profile: r.profile, disks: r.disks, faulty: r.faulty})
	a.allowDegraded(1)

	for i := range a.images {
		a.disks = append(a.disks, c.CacheDisk(a.getDiskID(i), a.images[i], 512))

		if i > 0 { // the first one is missing
			a.numbers[i] = c.Attach(a.getDiskID(i), a.images[i], harness.DiskOpts{Cache: a.disks[i]})
		}
	}

	a.mount(1)
	a.waitMissing(1, "without a disk")

	save := func(name string, size string) string {
		return c.RunPS(renderPS(saveScript, a.letter, "name", name, "size", size, "seed", "7"), 5*time.Minute).Stdout
	}

	out := save("before.bin", "50000")
	c.Expect(strings.Contains(out, "SAVED"), "B56 %s: saving a file without a disk: %s", r.profile, out)

	// the superblocks still work, as otherwise it would be them that make the commit fail
	for i := 1; i <= r.faulty; i++ {
		a.disks[i].FailWrites(cutSuperblocks(listUnreadable())...)
	}

	out = save("after.bin", "20000")
	c.Logf("B56 %s: %s", r.profile, strings.TrimSpace(out))
	c.Expect(strings.Contains(out, "REFUSED"),
		"B56 %s: a file was saved with one disk missing and %d failing: %s", r.profile, r.faulty, out)

	c.RunPS(renderPS("fsutil volume dismount {{l}}:\nmountvol {{l}}: /D", a.letter), 2*time.Minute)
	a.detachAll()

	for _, d := range a.disks {
		d.Stop()
	}
}
