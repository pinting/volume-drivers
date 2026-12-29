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

// testRemount dismounts the filesystem using fsutil (FSCTL_LOCK_VOLUME followed by
// FSCTL_DISMOUNT_VOLUME), and lets the next access mount it again, as Windows does for any volume.
// Each dismount has to work, and all files written before have to be readable. For WinLUKS, the
// check during cleanup that the driver can be unloaded finds any references to the volume's device
// object that are leaked by mounting or dismounting. WinExt4 used to leak the one that the I/O
// manager takes for each mount.
func testRemount(c *harness.Ctx) {
	const rounds = 25
	v := c.NewVolume(harness.VolumeSpec{ID: "f18", Size: 64 * MiB})
	// If the mount manager knows about a volume it has a GUID name in addition to its drive letter.
	// WinLUKS used to reuse device names after being reloaded, and then a volume that was opened again
	// had none.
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

		// The next access mounts the volume again, and everything written so far should be there.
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
