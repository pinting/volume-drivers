// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F27",
		Name: "shared-records",
		Run:  testSharedRecords,
		Title: "threads that write records of their own in one growing file, several to a sector, through cached, write-through and " +
			"unbuffered handles and a mapped view: everybody reads back what they wrote, also after a remount and on the host",
	})

	harness.Register(harness.Test{
		ID:   "F28",
		Name: "sqlite",
		Run:  testSharedDatabase,
		Title: "processes that write to one SQLite database (Windows' own winsqlite3.dll) in WAL, delete and truncate mode: every " +
			"transaction counts once, and the database is sound",
	})

	harness.Register(harness.Test{
		ID:   "F36",
		Name: "pages",
		Run:  testPages,
		Title: "pages written here and there in files that grow and shrink, each time with a flush, as databases and virtual machines " +
			"do: every page is what was written last, also after a remount and on the host",
	})

	harness.Register(harness.Test{
		ID:   "F48",
		Name: "overtaken-writes",
		Run:  testOvertakenWrites,
		Title: "files overwritten with unbuffered requests while a virus scanner or another program starts to read them: once the " +
			"writes are done, nobody gets the old data any more",
	})

	harness.Register(harness.Test{
		ID:   "F56",
		Name: "direct-and-cached",
		Run:  testDirectAndCached,
		Title: "threads that read and write one file with and without the cache, up to 32 unbuffered requests at a time: every " +
			"read returns what was written last, also after a remount and on the host",
	})
}

// checkSettled checks that all files on a volume are still the same after mounting it again, and on
// the host.
func checkSettled(c *harness.Ctx, v *harness.Volume) {
	want := c.HashGuestTree(v.Path(""))

	v.Remount()

	diffs := image.CompareTrees(want, c.HashGuestTree(v.Path("")))

	c.Expect(len(diffs) == 0,
		"%s: files differ after a remount: %s", v.Spec.ID, report.Head(strings.Join(diffs, "; "), 1500))

	v.FinishWith(want)
}

// checkNoOrphans checks on the host that there are no deleted files left on a Btrfs volume, which
// would only be freed by the next mount.
func checkNoOrphans(c *harness.Ctx, v *harness.Volume) {
	if c.FS.Name() != "btrfs" {
		return
	}

	v.Unmount()

	img := v.ExtractImage()

	defer os.Remove(img)

	count, err := btrfsfs.CountOrphans(img)

	c.Must(err, "looking for files without a name")
	c.Logf("%s: %d files without a name are left", v.Spec.ID, count)
	c.Expect(count == 0, "%s: %d deleted files still have their data after the dismount", v.Spec.ID, count)
	v.Mount()
}

func testPages(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f36", Size: 512 * MiB, NVMe: canUseNVMe(c)})
	command := fmt.Sprintf("%s pages %s 90 %d 2>&1 | Out-String", c.Tool("shared.exe"), v.Path(""), c.Seed)
	out := c.RunPS(command, 10*time.Minute).Stdout

	c.Expect(strings.Contains(out, "PAGES_OK"), "F36: %s", out)
	c.Logf("F36: %s", strings.TrimSpace(out))
	checkSettled(c, v)
}

func testSharedRecords(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f27", Size: 512 * MiB, NVMe: canUseNVMe(c)})

	for round := 0; round < 4; round++ {
		threads := []int{2, 5, 8, 16}[round]
		out := c.RunPS(fmt.Sprintf("%s records %s %d 20 %d 2>&1 | Out-String", c.Tool("shared.exe"),
			v.Path(fmt.Sprintf("records%d.bin", round)), threads, c.Seed+uint64(round)), 5*time.Minute).Stdout

		c.Expect(strings.Contains(out, "SHARED_OK"), "F27 with %d threads: %s", threads, out)
		c.Logf("F27 with %d threads: %s", threads, strings.TrimSpace(out))
	}

	checkSettled(c, v)
}

func testSharedDatabase(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f28", Size: 1024 * MiB, NVMe: canUseNVMe(c)})

	for _, mode := range []string{"wal", "delete", "truncate"} {
		command := fmt.Sprintf("%s sqlite %s 4 20 %s 2>&1 | Out-String", c.Tool("shared.exe"), v.Path(mode+".db"), mode)
		out := c.RunPS(command, 10*time.Minute).Stdout

		c.Expect(strings.Contains(out, "SQLITE_OK"), "F28 in %s mode: %s", mode, out)
		c.Logf("F28 in %s mode: %s", mode, strings.TrimSpace(out))
	}

	checkSettled(c, v)
}

// testOvertakenWrites once found that WinExt4 kept old data in memory, if a cached read came in
// while an unbuffered write was still on its way to the disk.
func testOvertakenWrites(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f48", Size: 512 * MiB, NVMe: canUseNVMe(c)})

	// the writes have to take a few milliseconds, so that a read can overtake them
	c.Must(c.VM.SlowWrites("f48", 100*1000*1000), "slowing down the disk")

	command := fmt.Sprintf("%s overtake %s 60 %d 2>&1 | Out-String", c.Tool("shared.exe"), v.Path("overtaken.bin"), c.Seed)
	out := c.RunPS(command, 10*time.Minute).Stdout

	c.Logf("F48: %s", strings.TrimSpace(out))
	c.Must(c.VM.SlowWrites("f48", 0), "speeding it up again")
	c.Expect(strings.Contains(out, "OVERTAKE_OK"), "F48: %s", out)
	checkSettled(c, v)
}

// testDirectAndCached never maps a file for writing. Drivers may take more care with files that have
// been, which the other tests do all the time.
func testDirectAndCached(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f56", Size: 512 * MiB, NVMe: canUseNVMe(c)})

	for round := range uint64(3) {
		command := fmt.Sprintf("%s direct %s 30 %d 2>&1 | Out-String", c.Tool("shared.exe"),
			v.Path(fmt.Sprintf("direct%d.bin", round)), c.Seed+round)
		out := c.RunPS(command, 10*time.Minute).Stdout

		c.Expect(strings.Contains(out, "DIRECT_OK"), "F56: %s", out)
		c.Logf("F56: %s", strings.TrimSpace(out))
	}

	if c.FS.Name() != "ntfs" { // see run_fsx_ntfs
		for i, size := range []int{12 << 10, 40 << 10, 16 * MiB} {
			model := c.Tool(fmt.Sprintf("f56_model%d", i))
			rc, out := c.Run(fmt.Sprintf("& %s fsx-unmapped %s %d 25000 %d %s", c.Tool("fsx.exe"),
				v.Path(fmt.Sprintf("fsx%d.bin", i)), c.Seed+uint64(i), size, model), time.Hour)

			c.Expect(rc == 0, "F56: fsx with up to %d bytes failed: %s\n%s", size, FindVerdict(out), report.Tail(out, 3000))
		}
	}

	checkSettled(c, v)
}
