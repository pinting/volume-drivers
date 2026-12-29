// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L5",
		Name: "flush",
		Run:  testFlush,
		Title: "flush propagation on a raw volume: every volume flush reaches the disk (a disk with a volatile write cache), " +
			"plain writes aren't turned into FUA writes, nothing is left unflushed after close",
	})
}

func testFlush(c *harness.Ctx) {
	const epochs = 5

	// Use a container that never had a filesystem, so that nothing gets mounted and writes something
	// when it's dismounted.
	container := c.CreateContainer("l5", luks.Default(), 128*MiB, "")

	c.ProtectHeader(container)

	cache := c.CacheDisk("l5", container.Path, 4096)
	volume := openWhole(c, "l5", container, harness.DiskOpts{Cache: cache}, "")
	before := cache.Stats()

	mustRunBlktest(c, "blktest", guesttools.BlkRun{
		Device:     volume.device,
		Seed:       c.Seed,
		Epochs:     epochs,
		IOs:        100,
		Threads:    4,
		MaxSectors: 64,
		Flags:      []string{"--fresh"},
	})

	after := cache.Stats()

	c.Expect(after.Flushes-before.Flushes >= epochs, "%d volume flushes didn't reach the disk: %d -> %d",
		epochs, before.Flushes, after.Flushes)

	c.Expect(after.FUAWrites == before.FUAWrites, "plain writes went to the disk as FUA (the cache isn't really on): %+v -> %+v",
		before, after)

	c.Logf("%d epochs: flushes %d -> %d, FUA writes %d -> %d", epochs, before.Flushes, after.Flushes, before.FUAWrites, after.FUAWrites)
	volume.close(c)
	c.Expect(cache.Stats().PendingAtoms == 0, "unflushed writes after close: %+v", cache.Stats())
}
