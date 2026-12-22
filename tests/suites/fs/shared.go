// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F27",
		Name: "shared-records",
		Run:  sharedRecords,
		Title: "threads that write records of their own in one growing file, several to a sector, through cached, write-through and " +
			"unbuffered handles and a mapped view: everybody reads back what they wrote, also after a remount and on the host",
	})
	harness.Register(harness.Test{
		ID:   "F28",
		Name: "sqlite",
		Run:  sharedDatabase,
		Title: "processes that write to one SQLite database (Windows' own winsqlite3.dll) in WAL, delete and truncate mode: every " +
			"transaction counts once, and the database is sound",
	})
}

// settled checks that every file of v is the same after a remount, and on the host.
func settled(c *harness.Ctx, v *harness.Volume) {
	want := c.GuestTree(v.Path(""))
	v.Remount()
	diffs := image.Compare(want, c.GuestTree(v.Path("")))
	c.Expect(len(diffs) == 0, "%s: files differ after a remount: %s", v.Spec.ID, report.Head(strings.Join(diffs, "; "), 1500))
	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.HostVerify(want)
	v.Done()
}

func sharedRecords(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f27", Size: 512 * MiB, NVMe: fsxOnNVMe(c)})
	for round := 0; round < 4; round++ {
		threads := []int{2, 5, 8, 16}[round]
		out := c.PS(fmt.Sprintf("%s records %s %d 20 %d 2>&1 | Out-String", c.Tool("shared.exe"),
			v.Path(fmt.Sprintf("records%d.bin", round)), threads, c.Seed+uint64(round)), 5*time.Minute).Stdout
		c.Expect(strings.Contains(out, "SHARED_OK"), "F27 with %d threads: %s", threads, out)
		c.Logf("F27 with %d threads: %s", threads, strings.TrimSpace(out))
	}
	settled(c, v)
}

func sharedDatabase(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f28", Size: 1024 * MiB, NVMe: fsxOnNVMe(c)})
	for _, mode := range []string{"wal", "delete", "truncate"} {
		out := c.PS(fmt.Sprintf("%s sqlite %s 4 20 %s 2>&1 | Out-String", c.Tool("shared.exe"), v.Path(mode+".db"), mode), 10*time.Minute).Stdout
		c.Expect(strings.Contains(out, "SQLITE_OK"), "F28 in %s mode: %s", mode, out)
		c.Logf("F28 in %s mode: %s", mode, strings.TrimSpace(out))
	}
	settled(c, v)
}
