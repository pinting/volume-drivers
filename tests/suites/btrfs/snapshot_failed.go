// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B54",
		Name:    "btrfs-snapshot-unwritten",
		OnlyEnc: "none",
		Run:     testSnapshotUnwritten,
		Title:   "a snapshot of files whose newest data the disk doesn't accept: it fails, rather than having the old data; once the disk works again it has the new data",
	})
}

func testSnapshotUnwritten(c *harness.Ctx) {
	a := newRefusingArray(c, "b54", "single")

	a.writeFiles("before", 9200)

	data := pattern.Bytes(c.Seed, 9300, 2*mib)
	file := c.Path("new.bin")

	c.Must(os.WriteFile(file, data, 0o644), "writing the file")
	c.Push(file)

	args := fmt.Sprintf(`%s:\ %s `, a.letter, c.Tool("new.bin"))

	a.disks[0].FailWrites(cutSuperblocks(a.findCopies("DATA")[0])...)

	out, ok := tryTool(c, "newsnap", args+"failed")

	c.Logf("B54: %d writes of data failed: %s", a.disks[0].Stats().FailedWrites, out)
	c.Expect(a.disks[0].Stats().FailedWrites > 0, "B54: no write failed")
	c.Expect(!ok, "B54: a snapshot was made, though the data of a file in it couldn't be written: %s", out)

	there := c.MustRunPS(renderPS(`Test-Path '{{l}}:\failed'`, a.letter), time.Minute)
	c.Expect(strings.Contains(there, "False"), "B54: the snapshot that failed exists")

	a.disks[0].FailWrites()
	runTool(c, "newsnap", args+"good")

	hash := image.HashBytes(data)

	for _, path := range []string{`new.bin`, `good\new.bin`} {
		c.Expect(c.HashFile(a.letter+`:\`+path) == hash, "B54: %s has other data", path)
	}

	a.checkFiles(a.want, "after the snapshots")
	a.remount()
	c.Expect(c.HashFile(a.letter+`:\good\new.bin`) == hash, "B54: the snapshot has other data after mounting it again")
	a.dismount()
	a.removeDisk(0)
}
