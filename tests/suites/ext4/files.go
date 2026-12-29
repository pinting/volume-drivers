// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:    "E5",
		Name:  "ext4-files",
		Run:   testFiles,
		Title: "files: Linux unwritten extents and holes, Windows hole punching, >4 GiB 1 KiB triple-indirect files, deep extent trees, truncate, 16 TiB sparse file",
	})
}

const unwrittenScript = `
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
	checkExtentFiles(c)
	checkBlockMapFiles(c)
}

func checkExtentFiles(c *harness.Ctx) {
	part := makePartition(c, "e5_4k", "", 256)

	changeWithWalker(c, part.image, "e5_unwritten",
		"create unw 644",
		"falloc unw 0 1048576 0",
		"write unw 4096 4096 42",
		"commit",
	)

	d := attachDisk(c, "e5a", "E5 4k extents", part, harness.DiskOpts{NVMe: true})

	d.mustRunPS(unwrittenScript, 2*time.Minute)

	for _, mode := range []string{"holes", "truncate", "frag", "16t"} {
		d.runTool("_OK", `files {{l}}:\ `+mode, 10*time.Minute)
	}

	d.finish(nil)
}

func checkBlockMapFiles(c *harness.Ctx) {
	part := makePartition(c, "e5_1k", "", 128, "-t", "ext3", "-b", "1024")
	d := attachDisk(c, "e5b", "E5 1k indirect", part, harness.DiskOpts{NVMe: true})

	d.runTool("FILES_BIG1K_OK", `files {{l}}:\ big1k`, 10*time.Minute)
	d.runTool("FILES_TRUNC_OK", `files {{l}}:\ truncate`, 10*time.Minute)
	d.runTool("FILES_RANGES_OK", `files {{l}}:\ ranges`, time.Minute)
	fs.RunSmallFsx(c, d.letter+":")

	// NTFS itself fails this one, as it does return these bytes
	tail := d.runPS(c.Tool("fsx.exe")+` tail {{l}}:\tail.bin 2>&1 | Out-String`, time.Minute)

	c.Expect(strings.Contains(tail, "TAIL_OK"), "E5: bytes past a file's end show when it grows:\n%s", tail)
	d.finish(nil)
}
