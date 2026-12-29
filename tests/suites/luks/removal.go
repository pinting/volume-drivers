// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"os"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L7",
		Name: "surprise-removal",
		Run:  testSurpriseRemoval,
		Title: "surprise removal under raw write load: the volume is torn down, the writer gets errors, every acknowledged " +
			"epoch is on the disk; a program with the raw volume open keeps safe removal and a close without --force from going ahead",
	})
}

func testSurpriseRemoval(c *harness.Ctx) {
	const payload = 128 * MiB

	seed := c.Seed + 111
	container := c.CreatePatternContainer("l7", luks.Default(), payload, seed)

	c.ProtectHeader(container)

	volume := openWhole(c, "l7", container, harness.DiskOpts{Removable: true}, "")

	checkVeto(c, volume)
	checkContent(c, "after a vetoed removal and close", volume.device, seed, payload)

	writer := startAckWriter(c, "l7", volume, seed, payload)

	writer.runFor(20 * time.Second)
	c.Detach("l7")
	c.Must(c.Guest.WaitExit(writer.pid, time.Minute), "waiting for blktest to end after the disk vanished")
	c.WaitNoneOpen(time.Minute, "the volume wasn't torn down after the surprise removal")

	decrypted := c.Decrypt(container)

	defer os.Remove(decrypted)

	c.Logf("surprise removal: %d acknowledged epochs intact", writer.check("the surprise removal", decrypted))

	// It should be possible to open the container again after attaching the disk.
	openWhole(c, "l7", container, harness.DiskOpts{Removable: true}, "").close(c)
}

// checkVeto checks that a program with an open handle for the raw volume prevents safe removal, and
// also closing without --force, and that the volume stays usable. There's no filesystem in this
// case that could refuse to lock the volume.
func checkVeto(c *harness.Ctx, volume openVolume) {
	holder := holdDevice(c, volume.device, "l7")
	out := c.Eject("l7")

	c.Expect(strings.Contains(out, "EJECT_VETOED"), "safe removal wasn't vetoed with the raw volume open:\n%s", out)
	c.Expect(strings.Contains(c.ReadStatus(), "active"), "the volume went away although the removal was vetoed")

	out = c.CloseExpecting(strconv.Itoa(volume.number), false, 4)

	c.Expect(strings.Contains(out, "in use"), "close of a raw volume in use: %s", out)
	c.Expect(strings.Contains(c.ReadStatus(), "active"), "the volume closed although a program had it open")
	c.Guest.Kill(holder)
}
