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
		ID:      "B35",
		Name:    "btrfs-array-memory",
		OnlyEnc: "none",
		Run:     testArrayMemory,
		Title: "each kind of request, hundreds of times, on RAID1, RAID10, RAID5 and RAID6, and reads that another disk has to answer: " +
			"none leaves memory of the kernel behind (each profile has its own code for writes and repairs)",
	})
}

// leakTimes is how often each request is repeated, so that a leak becomes noticeable.
const leakTimes = 300

func testArrayMemory(c *harness.Ctx) {
	for _, r := range redundant {
		if r.disks > 1 {
			checkArrayMemory(c, r)
		}
	}
}

func checkArrayMemory(c *harness.Ctx, r raid) {
	a := newArray(c, r.getID("b35"), r.profile, r.disks)

	a.expectNoLeaks("all disks working", "")

	for i := range a.disks {
		a.checkRepairs(i, r.faulty)
	}

	a.remount()
	checkClean(c, a.letter, r.profile+", after the repairs")
	a.finish()
}

// checkRepairs makes all reads fail on disk i, and on the following ones if more are allowed to,
// including for what has been repaired. So all reads have to use the other disks.
func (a *array) checkRepairs(i, faulty int) {
	before := a.countFailedReads()

	for k := range faulty {
		a.disks[(i+k)%len(a.disks)].FailReadsForGood(listUnreadable()...)
	}

	a.expectNoLeaks(fmt.Sprintf("disk %d unreadable", i), "read_from_disk")
	a.repairDisks()

	failed := a.countFailedReads() - before

	a.c.Logf("B35 %s, disk %d unreadable: %d reads failed", a.profile, i, failed)
	a.c.Expect(failed > leakTimes, "B35 %s, disk %d unreadable: only %d reads failed", a.profile, i, failed)
}

// expectNoLeaks makes the requests with word in their names, or all of them if it's empty.
func (a *array) expectNoLeaks(when, word string) {
	command := fmt.Sprintf(`%s %s:\pool %d %s 2>&1 | Out-String -Width 400`, a.c.Tool("pool.exe"), a.letter, leakTimes, word)
	out := a.c.RunPS(command, 20*time.Minute).Stdout

	a.c.Expect(strings.Contains(out, "POOL_DONE") && !strings.Contains(out, "LEAK") && !strings.Contains(out, "POOL_FAILED"), "B35 %s, %s: %s", a.profile, when, out)
	a.c.Logf("B35 %s, %s: nothing left behind", a.profile, when)
}
