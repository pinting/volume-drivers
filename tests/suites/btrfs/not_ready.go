// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B48",
		Name:    "btrfs-not-ready",
		OnlyEnc: "none",
		Run:     testNotReady,
		Title: "one of the disks of a RAID volume stays, but says that it isn't ready, while files are read and " +
			"written: everything goes on with the others, also after mounting again, and a scrub brings it up to date later",
	})
}

func testNotReady(c *harness.Ctx) {
	for _, r := range redundant {
		if r.disks > 1 {
			newDegradedArray(c, r).checkNotReady()
		}
	}
}

func (a *degradedArray) checkNotReady() {
	c := a.c
	stop, out := c.Tool("b48_stop.txt"), c.Tool("b48_"+a.profile+".txt")
	first := a.getDiskID(0)

	c.Remove(stop)

	for i := range a.images {
		a.attach(i)
	}

	a.mount(1)

	pid := c.Spawn(fmt.Sprintf(`%s readers %s:\read.bin 8 %s %s:\written.bin`, c.Tool("btrtest.exe"), a.letter, stop, a.letter), out)
	reading := func() bool { return strings.Count(c.ReadText(out), "READING") > 4 }

	c.Expect(wait.Until(time.Minute, time.Second, reading), "B48 %s: nothing gets read: %s", a.profile, c.ReadText(out))
	c.Must(c.VM.SetReady(first, false), "making the disk not ready")
	time.Sleep(45 * time.Second) // long enough for a commit
	c.MustRunPS(fmt.Sprintf("New-Item '%s' | Out-Null", stop), time.Minute)

	// Windows repeats requests to a disk that isn't ready, so what's running now can take a while.
	ended := wait.Until(5*time.Minute, time.Second, func() bool { return !c.Guest.Alive(pid) })
	result := c.ReadText(out)

	c.Logf("B48 %s: %s", a.profile, getLastLines(result, 2))
	c.Expect(ended && strings.Contains(result, "READERS_OK"), "B48 %s: %s", a.profile, report.Tail(result, 1500))
	hash := a.hashWritten() // also has everything written that isn't yet
	c.Must(c.VM.SetReady(first, true), "making the disk ready again")

	// The first disk's superblock is old now. Mounting the volume has to start from one of the others.
	a.remount()
	c.Expect(a.hashWritten() == hash, "B48 %s: what was written is lost after mounting again", a.profile)
	c.Logf("B48 %s: %s", a.profile, getLastLines(runTool(c, "scrub", a.letter), 2))
	checkClean(c, a.letter, "B48 "+a.profile+", after a scrub")
	a.eject()
}

func (a *degradedArray) hashWritten() string {
	return a.c.MustRunPS(renderPS(`{{flush}}
(Get-FileHash '{{l}}:\written.bin').Hash`, a.letter), 5*time.Minute)
}
