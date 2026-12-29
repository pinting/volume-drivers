// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F39",
		Name: "same-name",
		Run:  testSameName,
		// Windows' exFAT deadlocks in this test, with a create, a SetEndOfFile and the lazy writer
		// waiting for each other's locks. All of this is in exfat.sys.
		Needs:     hasJournal,
		NeedsWhat: "metadata journal, which exFAT lacks: Windows' own driver hangs in this test",
		Title: "threads that create or open the same name at the same moment (files, streams, directories, hard links): " +
			"it's one file for all of them, one alone creates it as new, one alone gets it unshared, what they write stays, and a deleted file's space is free once all have closed it",
	})
}

// testSameName is for a bug that made SQLite fail on Btrfs (F28). Processes started at the same
// time could both create its log, resulting in two files with the same name. Those that had opened
// the second one found it empty.
func testSameName(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f39", Size: 700 * MiB, NVMe: canUseNVMe(c)})
	command := fmt.Sprintf("%s %s 8 90 2>&1 | Out-String -Width 400", c.Tool("race.exe"), v.Path("race"))
	out := c.RunPS(command, 10*time.Minute).Stdout

	c.Logf("F39:\n%s", strings.TrimSpace(out))
	c.Expect(strings.Contains(out, "RACE_OK"), "F39: %s", out)
	checkNoOrphans(c, v)
	checkSettled(c, v)
}
