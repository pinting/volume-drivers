// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:    "E4",
		Name:  "ext4-dirs",
		Run:   testDirectories,
		Title: "directories: 2- and 3-level htree (large_dir) with tens of thousands of entries, churn, empty-dir checks, inline directories growing out of inode",
	})
}

func testDirectories(c *harness.Ctx) {
	checkWideDirectory(c)
	checkDeepDirectory(c)
	checkInlineDirectory(c)
}

func checkWideDirectory(c *harness.Ctx) {
	part := makePartition(c, "e4_4k", "", 256, "-O", "large_dir,dir_index", "-N", "60000")
	d := attachDisk(c, "e4a", "E4 25k htree", part, harness.DiskOpts{NVMe: true})

	d.runTool("DIRS_OK", `dirs {{l}}:\wide 25000`, 20*time.Minute)
	d.finish(nil)
}

func checkDeepDirectory(c *harness.Ctx) {
	part := makePartition(c, "e4_3lvl", "", 256, "-b", "1024", "-O", "large_dir,dir_index", "-N", "60000")
	d := attachDisk(c, "e4b", "E4 3-level", part, harness.DiskOpts{NVMe: true})

	d.runTool("DIRS_OK", `dirs {{l}}:\deep 45000 long`, 20*time.Minute) // (38000 are enough for the third level)
	d.dismount()

	img := d.extract()
	result, err := hostexec.Must(nil, "debugfs", "-R", "htree_dump /deep", img)

	c.Must(err, "E4: the directory's index")
	c.Expect(strings.Contains(result.Output(), "Indirect levels: 2\n"),
		"E4: the directory's index hasn't got three levels:\n%s", report.Head(result.Output(), 300))

	checkClean(c, img, d.what)
	d.remove(img)
}

func checkInlineDirectory(c *harness.Ctx) {
	part := makePartition(c, "e4_inl", "", 64, "-O", "inline_data")
	d := attachDisk(c, "e4c", "E4 inline dir", part, harness.DiskOpts{NVMe: true})

	d.runTool("DIRS_OK", `dirs {{l}}:\inl 300`, 10*time.Minute)
	fs.RunSmallFsx(c, d.letter+":")
	d.finish(d.readTree())
}
