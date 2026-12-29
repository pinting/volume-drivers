// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"slices"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "E17",
		Name:  "ext4-dismount",
		Run:   testDismount,
		Title: "dismount: files deleted while open are freed and the volume left clean; a locked volume that was written to directly keeps every byte",
	})
}

func testDismount(c *harness.Ctx) {
	for _, feature := range []string{"orphan_file", "^orphan_file"} {
		checkDismountWithUnlinked(c, feature)
	}

	for _, how := range []string{"dismount", "close"} {
		checkRawWrite(c, how)
	}
}

// checkDismountWithUnlinked dismounts a volume while there's still a handle open for a deleted
// file. After this the file's blocks have to be free and the volume clean, and the program with the
// handle should only get errors.
func checkDismountWithUnlinked(c *harness.Ctx, feature string) {
	part := makePartition(c, "e17", "", 64, "-O", feature)
	d := attachDisk(c, "e17", "E17 "+feature, part, harness.DiskOpts{})
	holder := d.holdUnlinked(c.Tool("e17_hold.txt"))
	rc, out := c.Run(d.render(`fsutil volume dismount {{l}}: 2>&1 | Out-String`), time.Minute)

	c.Expect(rc == 0, "%s: fsutil volume dismount: %s", d.what, out)
	d.pull() // before the volume gets mounted again, which would clean it up
	c.Guest.Kill(holder)
	checkDisk(c, d.path, d.what, false)
	d.remove()
}

// checkRawWrite checks that when the volume is dismounted or unlocked the filesystem doesn't
// overwrite what a program for formatting has written.
func checkRawWrite(c *harness.Ctx, how string) {
	const written = 0x5a

	d := attachDisk(c, "e17raw", "E17 raw write, "+how, makePartition(c, "e17raw", "", 64), harness.DiskOpts{})

	// make some changes that the filesystem has to write back
	d.mustRunPS(`1..200 | % { [IO.File]::WriteAllText("{{l}}:\f$_.txt", "x" * 5000) }`, time.Minute)
	d.runTool("RAW_OK", "rawwrite {{l}}: "+how, 2*time.Minute)
	d.pull()

	mbr, err := image.ReadAt(d.path, 0, 512)

	c.Must(err, "reading %s", d.path)

	start := int64(binary.LittleEndian.Uint32(mbr[0x1be+8:])) * 512
	content, err := image.ReadAt(d.path, start, 1<<20)

	c.Must(err, "reading %s", d.path)

	changed := slices.IndexFunc(content, func(b byte) bool { return b != written })

	c.Expect(changed < 0, "%s: byte %d of the volume was overwritten", d.what, changed)
	d.remove()
}
