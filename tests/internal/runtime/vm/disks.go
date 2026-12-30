// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"syscall"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/runtime/qmp"
)

// DiskOpts contains the options for attaching a test disk.
type DiskOpts struct {
	Sector    int  // logical sector size, defaults to 512
	Phys      int  // physical sector size, defaults to Sector
	Removable bool // set the removable bit (USB only)
	ReadOnly  bool // write-protected
	// attach it as an NVMe disk on a PCIe hotplug port rather than as USB storage, for which Windows
	// doesn't do TRIM
	NVMe   bool
	Serial string
	Cache  *nbdcache.Server // use this NBD server with a volatile cache instead of the image file
	// With Cache and USB: keep the FUA flag of writes. Otherwise QEMU removes it, which simulates a
	// bad disk.
	FUA       bool
	NoDiscard bool // accept TRIMs but keep the image allocated, for benchmarks
}

// Disk is a test disk that's attached.
type Disk struct {
	Image string
	Opts  DiskOpts
	port  string // PCIe root port, for NVMe
}

var hotplugPorts = []string{"rp1", "rp2"}

// createBlockNode returns the arguments of blockdev-add for the medium of a test disk. A flush by
// the guest doesn't have to reach the host's disk, as that only matters if the host crashes.
func createBlockNode(id, image string, o DiskOpts) qmp.Args {
	file := map[string]any{"driver": "file", "filename": image, "aio": "threads"}

	if o.Cache != nil {
		server := map[string]any{"type": "unix", "path": o.Cache.Socket}
		file = map[string]any{"driver": "nbd", "server": server, "export": "disk"}
	}

	file["node-name"] = "f" + id

	discard := "unmap"

	if o.NoDiscard {
		discard = "ignore"
	}

	return qmp.Args{
		"driver":    "raw",
		"node-name": "n" + id,
		"read-only": o.ReadOnly,
		"discard":   discard,
		"file":      file,
		"cache":     map[string]any{"direct": false, "no-flush": !o.FUA},
	}
}

// device returns the QOM path of the device that does the I/O for a test disk.
func (d *Disk) device(id string) string {
	dev := "/machine/peripheral/d" + id

	if !d.Opts.NVMe {
		dev += "/d" + id + ".0/legacy[0]" // usb-storage creates its SCSI disk without an ID
	}

	return dev
}

// findFreePort returns an unused PCIe hotplug port, or "".
func (m *Machine) findFreePort() string {
	var used []string

	for _, disk := range m.disks {
		used = append(used, disk.port)
	}

	for _, port := range hotplugPorts {
		if !slices.Contains(used, port) {
			return port
		}
	}

	return ""
}

// Attach hot-plugs an image as a USB or NVMe disk.
func (m *Machine) Attach(id, image string, o DiskOpts) error {
	if m.disks[id] != nil {
		return fmt.Errorf("there's a disk %s already", id)
	}

	o.Sector = cmp.Or(o.Sector, 512)
	o.Phys = cmp.Or(o.Phys, o.Sector)
	o.Serial = cmp.Or(o.Serial, GetSerial(id))
	disk := &Disk{Image: image, Opts: o}

	if o.NVMe {
		disk.port = m.findFreePort()

		if disk.port == "" {
			return fmt.Errorf("no free PCIe hotplug port for %s", id)
		}
	}

	if err := m.QMP("blockdev-add", createBlockNode(id, image, o), nil); err != nil {
		return err
	}

	if err := m.QMP("device_add", disk.createDevice(id), nil); err != nil {
		_ = m.QMP("blockdev-del", qmp.Args{"node-name": "n" + id}, nil)

		return err
	}

	m.disks[id] = disk

	return nil
}

// createDevice returns the arguments of device_add for a test disk.
func (d *Disk) createDevice(id string) qmp.Args {
	args := qmp.Args{
		"id":                  "d" + id,
		"drive":               "n" + id,
		"serial":              d.Opts.Serial,
		"logical_block_size":  d.Opts.Sector,
		"physical_block_size": d.Opts.Phys,
	}

	if d.Opts.NVMe {
		args["driver"] = "nvme"
		args["bus"] = d.port

		return args
	}

	args["driver"] = "usb-storage"
	args["bus"] = "xhci.0"
	args["removable"] = d.Opts.Removable

	if d.Opts.Cache != nil {
		args["write-cache"] = "on"
	}

	return args
}

// ChangeMedium replaces the medium of a test disk that was attached with Removable, like changing
// the card in a card reader. The disk itself stays, and the guest doesn't get asked.
func (m *Machine) ChangeMedium(id, image string) error {
	d := m.disks[id]

	if d == nil || !d.Opts.Removable {
		return fmt.Errorf("%s isn't a disk with removable media", id)
	}

	dev, node := d.device(id), "n"+id

	for _, step := range []struct {
		cmd  string
		args qmp.Args
	}{
		{"blockdev-open-tray", qmp.Args{"id": dev, "force": true}},
		{"blockdev-remove-medium", qmp.Args{"id": dev}},
		{"blockdev-del", qmp.Args{"node-name": node}},
		{"blockdev-add", createBlockNode(id, image, DiskOpts{})},
		{"blockdev-insert-medium", qmp.Args{"id": dev, "node-name": node}},
		{"blockdev-close-tray", qmp.Args{"id": dev}},
	} {
		if step.cmd == "blockdev-del" {
			time.Sleep(2 * time.Second) // nobody can change a card faster than this
		}

		if err := m.QMP(step.cmd, step.args, nil); err != nil {
			return fmt.Errorf("%s: %w", step.cmd, err)
		}
	}

	d.Image = image

	return nil
}

// failingFlushes is how many flushes fail of a disk that isn't ready.
const failingFlushes = 10

// SetReady makes a USB disk answer all requests with an error that says that it isn't ready, or
// work again. This is what a disk does that doesn't spin up any more. QEMU flushes the disk before it
// makes it ready again, so only the first few flushes fail.
func (m *Machine) SetReady(id string, ready bool) error {
	d := m.disks[id]

	if d == nil || d.Opts.NVMe {
		return fmt.Errorf("%s isn't a USB disk", id)
	}

	filter, node := "e"+id, createBlockNode(id, d.Image, d.Opts)

	if ready {
		node["file"] = "f" + id
	} else {
		var errors []map[string]any

		for _, kind := range []string{"read", "write"} {
			errors = append(errors, map[string]any{"event": "none", "iotype": kind, "errno": int(syscall.ENOMEDIUM)})
		}

		for range failingFlushes {
			errors = append(errors, map[string]any{
				"event": "none", "iotype": "flush", "errno": int(syscall.ENOMEDIUM), "once": true,
			})
		}

		err := m.QMP("blockdev-add", qmp.Args{
			"driver": "blkdebug", "node-name": filter, "image": "f" + id, "inject-error": errors,
		}, nil)

		if err != nil {
			return fmt.Errorf("adding the errors: %w", err)
		}

		node["file"] = filter
	}

	err := m.QMP("blockdev-reopen", qmp.Args{"options": []qmp.Args{node}}, nil)

	for i := 0; i < failingFlushes && ready && err != nil; i++ { // each try uses up one of the errors
		err = m.QMP("blockdev-reopen", qmp.Args{"options": []qmp.Args{node}}, nil)
	}

	if err != nil {
		return fmt.Errorf("blockdev-reopen: %w", err)
	}

	if ready {
		return m.QMP("blockdev-del", qmp.Args{"node-name": filter}, nil)
	}

	return nil
}

// SlowWrites limits the number of bytes that can be written per second, to simulate a slow USB
// stick. 0 means no limit.
func (m *Machine) SlowWrites(id string, bytesPerSecond int64) error {
	d := m.disks[id]

	if d == nil {
		return fmt.Errorf("there's no disk %s", id)
	}

	return m.QMP("block_set_io_throttle", qmp.Args{"id": d.device(id),
		"bps": 0, "bps_rd": 0, "bps_wr": bytesPerSecond, "iops": 0, "iops_rd": 0, "iops_wr": 0}, nil)
}

// GetSerial returns the default serial number of a test disk.
func GetSerial(id string) string {
	s := "WL" + strings.ToUpper(id)

	if len(s) > 20 {
		s = s[:20]
	}

	return s
}

// Detach unplugs a test disk and closes its image. For the guest this is a surprise removal.
func (m *Machine) Detach(id string) error {
	defer delete(m.disks, id)

	return m.unplug(id)
}

// DetachDead does the same as Detach for a disk whose requests all fail. Windows refuses to let go of
// an NVMe disk if a file system can't write its last changes to it, so ask again, like a user would.
// It tries each page in the cache by itself, which takes minutes if there are thousands of them. Returns
// how many times Windows had to be asked.
func (m *Machine) DetachDead(id string) (int, error) {
	defer delete(m.disks, id)

	var err error

	for asked := 1; asked <= mostAsked; asked++ {
		if err = m.unplug(id); !errors.Is(err, errKept) {
			return asked, err
		}
	}

	return mostAsked, err
}

const mostAsked = 30

var errKept = errors.New("the guest doesn't let go of the disk")

func (m *Machine) unplug(id string) error {
	if err := m.QMP("device_del", qmp.Args{"id": "d" + id}, nil); err != nil && !isRefused(err, "not found") {
		return err
	}

	if err := m.waitUnplugged(id); err != nil {
		return err
	}

	return wait.Tries(40, 250*time.Millisecond, func() error {
		err := m.QMP("blockdev-del", qmp.Args{"node-name": "n" + id}, nil)

		if isRefused(err, "Failed to find node") {
			return nil
		}

		return err
	})
}

// waitUnplugged waits until the guest has released an NVMe disk. For others this happens
// immediately.
func (m *Machine) waitUnplugged(id string) error {
	var err error

	gone := wait.Until(30*time.Second, 50*time.Millisecond, func() bool {
		var devices []deviceName

		err = m.QMP("qom-list", qmp.Args{"path": "/machine/peripheral"}, &devices)

		return err != nil || !slices.Contains(devices, deviceName{Name: "d" + id})
	})

	if !gone {
		return fmt.Errorf("%w %s", errKept, id)
	}

	return err
}

type deviceName struct {
	Name string `json:"name"`
}

func isRefused(err error, why string) bool {
	var refusal *qmp.Error

	return errors.As(err, &refusal) && strings.Contains(refusal.Desc, why)
}

// DetachAll unplugs every test disk.
func (m *Machine) DetachAll() error {
	var errs []error

	for _, id := range slices.Sorted(maps.Keys(m.disks)) {
		errs = append(errs, m.Detach(id))
	}

	return errors.Join(errs...)
}

// plug attaches disks with the same options as before.
func (m *Machine) plug(disks map[string]*Disk) error {
	for _, id := range slices.Sorted(maps.Keys(disks)) {
		if err := m.Attach(id, disks[id].Image, disks[id].Opts); err != nil {
			return err
		}
	}

	return nil
}

// BlockStats contains QEMU's I/O counters for a test disk.
type BlockStats struct {
	FlushOperations int64 `json:"flush_operations"`
	UnmapOperations int64 `json:"unmap_operations"`
	WrOperations    int64 `json:"wr_operations"`
}

// ReadBlockStats returns the I/O counters for a test disk.
func (m *Machine) ReadBlockStats(id string) (BlockStats, error) {
	var devices, nodes []blockStatsEntry

	if err := m.QMP("query-blockstats", nil, &devices); err != nil {
		return BlockStats{}, err
	}

	for _, entry := range devices {
		if entry.isDisk(id) {
			return entry.Stats, nil
		}
	}

	if err := m.QMP("query-blockstats", qmp.Args{"query-nodes": true}, &nodes); err != nil {
		return BlockStats{}, err
	}

	for _, entry := range nodes {
		if entry.NodeName == "n"+id {
			return entry.Stats, nil
		}
	}

	return BlockStats{}, fmt.Errorf("no block stats for %s", id)
}

type blockStatsEntry struct {
	Device   string     `json:"device"`
	QDev     string     `json:"qdev"`
	NodeName string     `json:"node-name"`
	Stats    BlockStats `json:"stats"`
}

func (e blockStatsEntry) isDisk(id string) bool {
	return strings.Contains(e.QDev, "/d"+id+"/") || strings.HasSuffix(e.QDev, "/d"+id) || e.QDev == "d"+id || e.Device == "n"+id
}
