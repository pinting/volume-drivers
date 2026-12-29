// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package luks contains the tests for the LUKS layer, i.e. the decrypted block device itself
// without a filesystem. blktest writes and checks its patterns, and the results are checked on the
// host after decrypting them with cryptsetup.
package luks

import (
	"fmt"
	"strconv"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

const (
	MiB = 1 << 20
	GiB = 1 << 30
	TiB = 1 << 40

	passphrase = harness.Passphrase
)

// register registers a test for LUKS without a filesystem (fs=none, enc=luks).
func register(test harness.Test) {
	test.RawBlock = true
	test.OnlyEnc = "luks"

	harness.Register(test)
}

// openVolume is a container that was opened without a drive letter, for using its block device.
type openVolume struct {
	disk   int    // disk number
	number int    // volume number
	device string // path in the guest
	output string // output of winluks open
}

// openWhole attaches a container as a whole disk and opens it.
func openWhole(c *harness.Ctx, id string, container *luks.Container, opts harness.DiskOpts, args string) openVolume {
	disk := c.Attach(id, container.Path, opts)
	volume := openDevice(c, fmt.Sprintf("disk%d", disk), args)
	volume.disk = disk

	return volume
}

func openDevice(c *harness.Ctx, device, args string) openVolume {
	opened := c.Open(device, passphrase, "--no-letter "+args)

	return openVolume{
		number: opened.Volume,
		device: guesttools.GetVolumeDevice(opened.Volume),
		output: opened.Output,
	}
}

func (v openVolume) close(c *harness.Ctx) {
	c.Close(strconv.Itoa(v.number))
}

// getSector returns the sector size of a volume, which is the larger of the container's and the
// disk's.
func getSector(container *luks.Container, diskSector int) int {
	return max(container.Sector, diskSector)
}
