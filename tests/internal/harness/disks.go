// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/runtime/vm"
)

// DiskOpts re-exports VM disk attachment options.
type DiskOpts = vm.DiskOpts

// Attach hot-plugs img into the VM as test disk id and returns its Windows disk number.
func (c *Ctx) Attach(id, img string, o DiskOpts) int {
	o.Serial = vm.GetSerial(id)

	c.Must(c.VM.Attach(id, img, o), "attaching %s", id)

	diskNum, err := c.Guest.WaitDisk(o.Serial, time.Minute)

	c.Must(err, "attaching %s", id)
	// Windows remembers the Offline state for reused PCIe hotplug NVMe ports and USB serials.
	c.RunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $false -ErrorAction SilentlyContinue", diskNum), time.Minute)

	if o.Cache != nil && !o.NVMe { // (Windows has the cache of an NVMe disk on, unless it's told otherwise)
		c.Must(c.Guest.EnableWriteCache(o.Serial), "enabling write cache on %s", id)

		diskNum, err = c.Guest.WaitDisk(o.Serial, time.Minute)

		c.Must(err, "waiting for %s after enabling write cache", id)
	}

	return diskNum
}

// Detach unplugs test disk id from the VM.
func (c *Ctx) Detach(id string) {
	c.Must(c.VM.Detach(id), "detaching %s", id)
}

// DetachAll unplugs all test disks from the VM.
func (c *Ctx) DetachAll() {
	c.Must(c.VM.DetachAll(), "detaching test disks")
}

// DiskNumber waits for test disk id (e.g. after a reboot) and returns its Windows disk number.
func (c *Ctx) DiskNumber(id string) int {
	n, err := c.Guest.WaitDisk(vm.GetSerial(id), time.Minute)

	c.Must(err, "finding disk %s", id)

	return n
}

// CacheDisk starts an in-process NBD volatile write cache in front of img.
func (c *Ctx) CacheDisk(id, img string, atom int) *nbdcache.Server {
	s, err := nbdcache.Start(img, c.Path("nbd_"+id+".sock"), atom)

	c.Must(err, "starting cache disk %s", id)

	c.caches = append(c.caches, s)

	return s
}

// Eject asks for the safe removal of a test disk, as the tray icon does; returns ejector.exe's
// output: EJECT_OK, or EJECT_VETOED and by whom.
func (c *Ctx) Eject(id string) string {
	return c.RunPS(c.Tool("ejector.exe")+" "+vm.GetSerial(id), 0).Stdout
}

// EjectIdle safely removes a disk that nothing uses. Explorer, Defender or the indexer may look at
// a new volume just then and veto it: a user tries again, as this does.
func (c *Ctx) EjectIdle(id string) {
	var out string
	ok := wait.Until(20*time.Second, time.Second, func() bool {
		if out = c.Eject(id); !strings.Contains(out, "EJECT_OK") {
			c.Logf("safe removal of %s refused when idle:\n%s", id, out)

			return false
		}

		return true
	})

	c.Expect(ok, "safe removal of the idle disk %s failed:\n%s", id, out)
}
