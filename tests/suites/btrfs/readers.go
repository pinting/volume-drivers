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
		ID:      "B47",
		Name:    "btrfs-pulled-under-readers",
		OnlyEnc: "none",
		Run:     testPulledUnderReaders,
		Title: "one of the two disks of a RAID1 volume is pulled out and plugged in again, many times, while many threads read past the " +
			"cache: none of them notices, and Windows doesn't crash",
	})
}

func testPulledUnderReaders(c *harness.Ctx) {
	a := newDegradedArray(c, raid{profile: "raid1", disks: 2})
	stop, out := c.Tool("b47_stop.txt"), c.Tool("b47_out.txt")

	c.Remove(stop)
	a.allowDegraded(1)
	a.attach(0, 1)
	a.mount(1)

	pid := c.Spawn(fmt.Sprintf(`%s readers %s:\read.bin 32 %s`, c.Tool("btrtest.exe"), a.letter, stop), out)
	reading := func() bool { return strings.Count(c.ReadText(out), "READING") > 2 }

	c.Expect(wait.Until(time.Minute, time.Second, reading), "B47: nothing gets read: %s", c.ReadText(out))

	for round := range harness.GetEnvInt("B47_PULLS", 25) {
		c.Logf("B47: round %d, %s", round, getLastLines(c.ReadText(out), 1))
		c.Detach(a.getDiskID(0))
		a.numbers[0] = -1
		a.waitMissing(1, "a disk pulled out")
		a.attach(0)
		a.waitMissing(0, "a disk plugged in again")
	}

	c.MustRunPS(fmt.Sprintf("New-Item '%s' | Out-Null", stop), time.Minute)

	ended := wait.Until(time.Minute, time.Second, func() bool { return !c.Guest.Alive(pid) })
	result := c.ReadText(out)

	for line := range strings.Lines(result) {
		if strings.Contains(line, "error") { // the first few reads that failed
			c.Logf("B47: %s", strings.TrimSpace(line))
		}
	}

	c.Logf("B47: %s", getLastLines(result, 2))

	if !strings.Contains(result, "READERS_OK") {
		c.Logf("Windows' log:\n%s", c.RecentDeviceEvents())
	}

	c.Expect(ended && strings.Contains(result, "READERS_OK"), "B47: %s", report.Tail(result, 1500))
	c.Logf("B47: %s", getLastLines(runTool(c, "scrub", a.letter), 2))
	checkClean(c, a.letter, "B47, after a scrub")
	a.eject()
}
