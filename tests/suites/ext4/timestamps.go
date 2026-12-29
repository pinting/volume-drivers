// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "E10",
		Name:  "ext4-timestamps",
		Run:   testTimestamps,
		Title: "timestamps: pre-1970, post-2038, near-2446 limit, sub-second precision, and crtime round-trip on 256-byte and 128-byte inodes",
	})
}

func testTimestamps(c *harness.Ctx) {
	large := attachDisk(c, "e10_256", "E10 256-byte inodes", makePartition(c, "e10_256", "", 64, "-I", "256"), harness.DiskOpts{})

	large.runTool("TIMES_OK", `times {{l}}:\`, 5*time.Minute)
	large.finish(large.readTree())

	// Inodes with 128 bytes have 32-bit signed seconds (1901 to 2038), and no creation time or
	// nanoseconds.
	small := attachDisk(c, "e10_128", "E10 128-byte inodes", makePartition(c, "e10_128", "", 64, "-I", "128"), harness.DiskOpts{})

	small.mustRunPS(`
[IO.File]::WriteAllText('{{l}}:\t128.txt', 'x')
[IO.File]::SetLastWriteTimeUtc('{{l}}:\t128.txt', [DateTime]::new(2025, 6, 15, 12, 0, 0, [DateTimeKind]::Utc))`, time.Minute)

	small.finish(small.readTree())
}
