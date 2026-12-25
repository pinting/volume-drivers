// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F18",
		Name:  "remount",
		Run:   testRemount,
		Title: "25 dismounts with fsutil, each followed by the automatic remount, keep every file; nothing stays referenced (the WinLUKS image unloads)",
	})
}

// testRemount dismounts the mounted file system with fsutil (FSCTL_LOCK_VOLUME, then
// FSCTL_DISMOUNT_VOLUME) and lets the next access mount it again, as Windows does with any
// volume. Every dismount has to succeed and every file written before has to read back.
// On WinLUKS, the cleanup's unload check catches a reference that a mount or dismount
// leaves on the volume's device object (WinExt4 once kept the one the I/O manager takes
// for every mount).
func testRemount(c *harness.Ctx) {
	const rounds = 25
	v := c.NewVolume(harness.VolumeSpec{ID: "f18", Size: 64 * MiB})
	// a volume the mount manager knows fully has a volume GUID name besides its letter
	// (WinLUKS once reused device names across driver loads, and a reopened volume had none)
	guid := func(when string) {
		out := strings.TrimSpace(c.RunPS(fmt.Sprintf(`mountvol %s:\ /L`, v.Letter), time.Minute).Stdout)

		c.Expect(strings.HasPrefix(out, `\\?\Volume{`), "%s: %s: has no volume GUID name: %q", when, v.Letter, out)
	}

	guid("mounted")

	for i := 0; i < rounds; i++ {
		rc, out := c.Run(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Set-Content -LiteralPath '%s' -Value 'round %d' -NoNewline
fsutil volume dismount %s: 2>&1 | Out-String`, v.Path(fmt.Sprintf("r%02d.txt", i)), i, v.Letter), 2*time.Minute)

		c.Expect(rc == 0, "round %d: fsutil volume dismount failed (%d):\n%s", i, rc, report.Tail(out, 1000))

		// the next access mounts the volume again; everything written so far is there
		got := c.RunPS(fmt.Sprintf(`
foreach ($j in 0..%d) { $p = '%s:\r{0:D2}.txt' -f $j; if (Test-Path -LiteralPath $p) { "$j=" + (Get-Content -LiteralPath $p -Raw) } else { "$j=MISSING" } }`,
			i, v.Letter), 2*time.Minute).Stdout

		for j := 0; j <= i; j++ {
			c.Expect(strings.Contains(got, fmt.Sprintf("%d=round %d", j, j)),
				"round %d: r%02d.txt after the remount:\n%s", i, j, report.Tail(got, 1000))
		}
	}

	guid("after the remounts")
	v.Finish()
}
