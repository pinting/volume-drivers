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

// DiskOpts contains the options for attaching a disk to the VM.
type DiskOpts = vm.DiskOpts

// Attach hot-plugs img into the VM as test disk id, and returns its disk number in Windows.
func (c *Ctx) Attach(id, img string, o DiskOpts) int {
	diskNum, err := c.TryAttach(id, img, o, time.Minute)

	if err != nil {
		c.Logf("Windows' log after the failed arrival of %s:\n%s", id, c.RecentDeviceEvents())
		c.Guest.MarkStuck() // a driver might be holding up all new devices, which a dump shows
	}

	c.Must(err, "attaching %s", id)

	return diskNum
}

// TryAttach does the same as Attach, but returns an error if Windows doesn't find the disk in time.
func (c *Ctx) TryAttach(id, img string, o DiskOpts, timeout time.Duration) (int, error) {
	o.Serial = vm.GetSerial(id)

	c.Must(c.VM.Attach(id, img, o), "attaching %s", id)

	diskNum, err := c.Guest.WaitDisk(o.Serial, timeout)
	if err != nil {
		return 0, err
	}

	// If a PCIe port or USB serial number has been used before, Windows remembers whether the disk was
	// offline.
	c.RunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $false -ErrorAction SilentlyContinue", diskNum), time.Minute)

	if o.Cache != nil && !o.NVMe { // Windows enables the cache of NVMe disks by default
		c.Must(c.Guest.EnableWriteCache(o.Serial), "enabling write cache on %s", id)

		diskNum, err = c.Guest.WaitDisk(o.Serial, time.Minute)

		c.Must(err, "waiting for %s after enabling write cache", id)
	}

	return diskNum, nil
}

// Detach unplugs a test disk from the VM.
func (c *Ctx) Detach(id string) {
	err := c.VM.Detach(id)

	if err != nil {
		c.Logf("Windows' log after the failed removal of %s:\n%s", id, c.RecentDeviceEvents())
	}

	c.Must(err, "detaching %s", id)
}

// RecentDeviceEvents returns what Windows has logged about devices in the last two minutes. An NVMe
// disk only gets removed if Windows agrees to it, and it names the process that prevented it.
func (c *Ctx) RecentDeviceEvents() string {
	r, err := c.Guest.RunPS(`Get-WinEvent -FilterHashtable @{LogName='System'; StartTime=(Get-Date).AddMinutes(-2)} -ErrorAction SilentlyContinue |
    Where-Object ProviderName -match 'PnP|disk|USB|stornvme|volmgr|partmgr|Ntfs|pci' | Sort-Object TimeCreated |
    Group-Object ProviderName, Id, Message | ForEach-Object { $first = $_.Group[0]
        "$($first.TimeCreated.ToString('HH:mm:ss.fff')) $($first.ProviderName) $($first.Id): $($first.Message) ($($_.Count) times)" }
Get-PnpDevice -PresentOnly -Class DiskDrive, Volume | ForEach-Object { "$($_.Status) $($_.Problem) $($_.InstanceId)" }`, time.Minute)

	if err != nil {
		return err.Error()
	}

	return strings.TrimSpace(r.Stdout + r.Stderr)
}

// DetachAll unplugs all test disks from the VM.
func (c *Ctx) DetachAll() {
	c.Must(c.VM.DetachAll(), "detaching test disks")
}

// DiskNumber waits for a test disk to appear, for instance after a reboot, and returns its disk
// number in Windows.
func (c *Ctx) DiskNumber(id string) int {
	n, err := c.Guest.WaitDisk(vm.GetSerial(id), time.Minute)

	c.Must(err, "finding disk %s", id)

	return n
}

// CacheDisk starts an NBD server in this process that provides a volatile write cache for img.
func (c *Ctx) CacheDisk(id, img string, atom int) *nbdcache.Server {
	s, err := nbdcache.Start(img, c.Path("nbd_"+id+".sock"), atom)

	c.Must(err, "starting cache disk %s", id)

	c.caches = append(c.caches, s)

	return s
}

// Eject safely removes a test disk, like the icon in the notification area. It returns the output
// of ejector.exe, i.e. EJECT_OK, or EJECT_VETOED and what refused it.
func (c *Ctx) Eject(id string) string {
	return c.RunPS(c.Tool("ejector.exe")+" "+vm.GetSerial(id), 0).Stdout
}

// EjectIdle safely removes a disk that nobody is using. Explorer, Defender or the indexer might be
// looking at a new volume at that moment and refuse, so this tries again like a user would.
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
