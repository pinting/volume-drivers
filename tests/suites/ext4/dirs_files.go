// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/common/report"
)

func init() {
	register(harness.Test{
		ID:    "E4",
		Name:  "ext4-dirs",
		Run:   testDirectories,
		Title: "directories: 2- and 3-level htree (large_dir) with tens of thousands of entries, churn, empty-dir checks, inline directories growing out of inode",
	})
	register(harness.Test{
		ID:    "E5",
		Name:  "ext4-files",
		Run:   testFiles,
		Title: "files: Linux unwritten extents and holes, Windows hole punching, >4 GiB 1 KiB triple-indirect files, deep extent trees, truncate, 16 TiB sparse file",
	})
}

// ---- E4: Directories ----

func testDirectories(c *harness.Ctx) {
	testWideHtreeDir(c)
	testDeepLongNameDir(c)
	testInlineDirGrowth(c)
}

func testWideHtreeDir(c *harness.Ctx) {
	part := mkfsExt4(c, "e4_4k", "", 256, "-O", "large_dir,dir_index", "-N", "60000")
	disk, diskNum, letter := attachSingleExt4(c, "e4a", part, harness.DiskOpts{NVMe: true}, "E4 4k wide")
	defer os.Remove(disk)

	out := runE4Test(c, fmt.Sprintf(`dirs %s:\wide 25000`, letter), 20*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E4 wide: %s", out)
	dismountAndVerify(c, "e4a", diskNum, letter, disk, "E4 25k htree", nil, 512)
}

func testDeepLongNameDir(c *harness.Ctx) {
	part := mkfsExt4(c, "e4_3lvl", "", 256, "-b", "1024", "-O", "large_dir,dir_index", "-N", "20000")
	disk, diskNum, letter := attachSingleExt4(c, "e4b", part, harness.DiskOpts{NVMe: true}, "E4 3-level")
	defer os.Remove(disk)

	out := runE4Test(c, fmt.Sprintf(`dirs %s:\deep 4000 long`, letter), 20*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E4 3-level: %s", out)
	dismountAndDetach(c, "e4b", diskNum, letter)

	imgs := extractExt4Partitions(c, disk)
	c.Expect(len(imgs) == 1, "E4 3-level: expected 1 ext4 partition")
	defer os.Remove(imgs[0])

	dump, _ := exec.Command("debugfs", "-R", "htree_dump /deep", imgs[0]).CombinedOutput()
	c.Logf("E4 3-level htree header: %s", report.Head(string(dump), 300))
	e2out, err := exec.Command("e2fsck", "-fn", imgs[0]).CombinedOutput()
	c.Expect(err == nil, "E4 3-level e2fsck: %v\n%s", err, report.Tail(string(e2out), 3000))
}

func testInlineDirGrowth(c *harness.Ctx) {
	part := mkfsExt4(c, "e4_inl", "", 64, "-O", "inline_data")
	disk, diskNum, letter := attachSingleExt4(c, "e4c", part, harness.DiskOpts{NVMe: true}, "E4 inline")
	defer os.Remove(disk)

	out := runE4Test(c, fmt.Sprintf(`dirs %s:\inl 300`, letter), 10*time.Minute)
	c.Expect(strings.Contains(out, "DIRS_OK"), "E4 inline: %s", out)
	dismountAndVerify(c, "e4c", diskNum, letter, disk, "E4 inline dir", guestWalk(c, letter+`:\`), 512)
}

// ---- E5: Files ----

const verifyUnwrittenPS = `
$bytes = [IO.File]::ReadAllBytes('{{l}}:\unw')
if ($bytes.Length -ne 1048576) { throw "unexpected length $($bytes.Length)" }
for ($i = 0; $i -lt 4096; $i++) {
    if ($bytes[$i] -ne 0) { throw "non-zero byte before written block at $i" }
}
for ($i = 8192; $i -lt 16384; $i++) {
    if ($bytes[$i] -ne 0) { throw "non-zero byte after written block at $i" }
}
`

func testFiles(c *harness.Ctx) {
	testExtentFiles(c)
	testIndirectBlockFiles(c)
}

func testExtentFiles(c *harness.Ctx) {
	part := mkfsExt4(c, "e5_4k", "", 256)
	runHostWalkScript(c, part.img, "e5_unwritten",
		"create unw 644\nfalloc unw 0 1048576 0\nwrite unw 4096 4096 42\ncommit\n")

	disk, diskNum, letter := attachSingleExt4(c, "e5a", part, harness.DiskOpts{NVMe: true}, "E5 4k extents")
	defer os.Remove(disk)

	c.MustPS(harness.RenderPS(verifyUnwrittenPS, map[string]string{"l": letter}), 2*time.Minute)
	for _, mode := range []string{"holes", "truncate", "frag", "16t"} {
		out := runE4Test(c, fmt.Sprintf(`files %s:\ %s`, letter, mode), 10*time.Minute)
		c.Expect(strings.Contains(out, "_OK"), "E5 %s: %s", mode, out)
	}
	dismountAndVerify(c, "e5a", diskNum, letter, disk, "E5 4k extents", nil, 512)
}

func testIndirectBlockFiles(c *harness.Ctx) {
	part := mkfsExt4(c, "e5_1k", "", 128, "-t", "ext3", "-b", "1024")
	disk, diskNum, letter := attachSingleExt4(c, "e5b", part, harness.DiskOpts{NVMe: true}, "E5 1k indirect")
	defer os.Remove(disk)

	out := runE4Test(c, fmt.Sprintf(`files %s:\ big1k`, letter), 10*time.Minute)
	c.Expect(strings.Contains(out, "FILES_BIG1K_OK"), "E5 big1k: %s", out)
	out = runE4Test(c, fmt.Sprintf(`files %s:\ truncate`, letter), 10*time.Minute)
	c.Expect(strings.Contains(out, "FILES_TRUNC_OK"), "E5 1k truncate: %s", out)
	dismountAndVerify(c, "e5b", diskNum, letter, disk, "E5 1k indirect", nil, 512)
}
