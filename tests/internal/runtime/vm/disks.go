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
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/runtime/qmp"
)

// DiskOpts describe how a test disk is plugged in.
type DiskOpts struct {
	Sector    int  // logical sector size (default 512)
	Phys      int  // physical sector size (default: Sector)
	Removable bool // USB: the removable-media bit
	ReadOnly  bool // write-protected
	NVMe      bool // an NVMe disk on a PCIe hotplug port instead of USB storage (Windows doesn't TRIM USB disks)
	Serial    string
	Cache     *nbdcache.Server // served through a volatile-cache NBD disk instead of the image file
	FUA       bool             // with Cache, USB: writes marked FUA stay so. Else QEMU takes the mark away, as a bad disk would
	NoDiscard bool             // TRIM is accepted but leaves the image's storage allocated (benchmarks)
}

// Disk is a plugged-in test disk.
type Disk struct {
	Image string
	Opts  DiskOpts
	port  string // NVMe: its PCIe root port
}

var hotplugPorts = []string{"rp1", "rp2"}

// createBlockNode returns the arguments of blockdev-add for test disk id's medium. A flush of the guest's needn't reach
// the host's disk: only the host's crash would lose it.
func createBlockNode(id, image string, o DiskOpts) qmp.Args {
	file := map[string]any{"driver": "file", "filename": image, "aio": "threads"}

	if o.Cache != nil {
		server := map[string]any{"type": "unix", "path": o.Cache.Socket}
		file = map[string]any{"driver": "nbd", "server": server, "export": "disk"}
	}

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

// device is the QOM path of the device that does test disk id's I/O.
func (d *Disk) device(id string) string {
	dev := "/machine/peripheral/d" + id

	if !d.Opts.NVMe {
		dev += "/d" + id + ".0/legacy[0]" // (the SCSI disk that usb-storage makes for itself has no id)
	}

	return dev
}

// findFreePort returns a PCIe hotplug port without a disk, or "".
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

// Attach hot-plugs image as test disk id: USB storage, or NVMe.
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

// createDevice returns the arguments of device_add for test disk id.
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

// ChangeMedium swaps the medium of test disk id (attached with Removable) for image, as
// someone does with the card in a card reader: the disk stays, nobody asks the guest.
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
			time.Sleep(2 * time.Second) // nobody changes a card faster
		}

		if err := m.QMP(step.cmd, step.args, nil); err != nil {
			return fmt.Errorf("%s: %w", step.cmd, err)
		}
	}

	d.Image = image

	return nil
}

// SlowWrites limits what the disk writes in a second, as slow USB sticks do; 0: no limit.
func (m *Machine) SlowWrites(id string, bytesPerSecond int64) error {
	d := m.disks[id]

	if d == nil {
		return fmt.Errorf("there's no disk %s", id)
	}

	return m.QMP("block_set_io_throttle", qmp.Args{"id": d.device(id),
		"bps": 0, "bps_rd": 0, "bps_wr": bytesPerSecond, "iops": 0, "iops_rd": 0, "iops_wr": 0}, nil)
}

// GetSerial is the serial number a test disk gets by default.
func GetSerial(id string) string {
	s := "WL" + strings.ToUpper(id)

	if len(s) > 20 {
		s = s[:20]
	}

	return s
}

// Detach unplugs test disk id (a surprise removal for the guest) and releases its image.
func (m *Machine) Detach(id string) error {
	defer delete(m.disks, id)

	return m.unplug(id)
}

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

// waitUnplugged waits until the guest has let go of an NVMe disk. Others go at once.
func (m *Machine) waitUnplugged(id string) error {
	var err error

	gone := wait.Until(30*time.Second, 50*time.Millisecond, func() bool {
		var devices []deviceName

		err = m.QMP("qom-list", qmp.Args{"path": "/machine/peripheral"}, &devices)

		return err != nil || !slices.Contains(devices, deviceName{Name: "d" + id})
	})

	if !gone {
		return fmt.Errorf("the guest doesn't let go of the disk %s", id)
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

// plug attaches disks as they were attached before.
func (m *Machine) plug(disks map[string]*Disk) error {
	for _, id := range slices.Sorted(maps.Keys(disks)) {
		if err := m.Attach(id, disks[id].Image, disks[id].Opts); err != nil {
			return err
		}
	}

	return nil
}

// BlockStats are QEMU's I/O counters of a test disk.
type BlockStats struct {
	FlushOperations int64 `json:"flush_operations"`
	UnmapOperations int64 `json:"unmap_operations"`
	WrOperations    int64 `json:"wr_operations"`
}

// ReadBlockStats returns the I/O counters of test disk id.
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
