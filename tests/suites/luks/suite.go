// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package luks holds the tests of the LUKS layer: the decrypted block device itself, used
// raw (no file system on it). Data is written and checked with blktest's deterministic
// pattern and verified on the host by cryptsetup's own decryption.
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

// register registers a pure LUKS raw-block test (no file system: fs=none, enc=luks).
func register(test harness.Test) {
	test.RawBlock = true
	test.OnlyEnc = "luks"

	harness.Register(test)
}

// openVolume is a container that is open without a drive letter, to use its block device.
type openVolume struct {
	disk   int    // the number of the disk it's on
	number int    // the volume's
	device string // its path in the guest
	output string // of winluks open
}

// openWhole plugs a container in as a whole disk and opens it.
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

// getSector is the sector size of a volume on a disk: the larger of the two.
func getSector(container *luks.Container, diskSector int) int {
	return max(container.Sector, diskSector)
}
