// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	register(harness.Test{
		ID:      "B57",
		Name:    "btrfs-add-failing-disk",
		OnlyEnc: "none",
		Run:     testAddFailingDisk,
		Title: "adding a disk that refuses writes: this has to fail without changing the volume, " +
			"which can still be mounted without that disk, and adding the disk works once it accepts writes",
	})
}

func testAddFailingDisk(c *harness.Ctx) {
	const added = "b57a2"

	a := newArray(c, "b57", "single", 1)
	want := image.Files{"before.bin": pattern.Bytes(c.Seed, 5700, 3*mib+77)}

	putFiles(c, a.letter, want, "")
	c.Must(image.CreateSparse(a.getAddedImage(2), addedDisk+3*512), "making a disk")

	disk := c.CacheDisk(added, a.getAddedImage(2), 512)
	number := c.Attach(added, a.getAddedImage(2), harness.DiskOpts{Cache: disk})
	args := fmt.Sprintf("%s %d", a.letter, number)

	disk.FailWrites(nbdcache.Range{Start: 0, End: addedDisk + 3*512})

	out, ok := tryTool(c, "adddev", args)
	c.Logf("B57: %s", out)
	c.Expect(!ok, "B57: a disk that refuses writes was added")
	disk.FailWrites()

	// this causes another commit, and then Windows reads everything again
	more := image.Files{"after.bin": pattern.Bytes(c.Seed, 5701, mib+5)}
	putFiles(c, a.letter, more, "")
	want["after.bin"] = more["after.bin"]
	a.remount()
	checkDevices(c, a, 1)
	a.checkFiles(want.Hash(), "after a disk couldn't be added")

	img := a.copyMedium(0)
	checkHostFiles(c, img, want.Hash(), "after a disk couldn't be added")
	c.Must(os.Remove(img), "removing the copy")

	runTool(c, "adddev", args)
	a.remount()
	checkDevices(c, a, 1, 2)
	a.checkFiles(want.Hash(), "with the disk")
	c.RunPS(renderPS("fsutil volume dismount {{l}}:\nmountvol {{l}}: /D", a.letter), 2*time.Minute)
	c.Detach(added)
	disk.Stop()
	a.removeDisk(0)
	c.Must(os.Remove(a.getAddedImage(2)), "removing an image")
}
