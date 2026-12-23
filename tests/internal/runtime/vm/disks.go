// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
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
	NoDiscard bool             // TRIM is accepted but leaves the image's storage allocated (benchmarks)
}

// Disk is a plugged-in test disk.
type Disk struct {
	Image string
	Opts  DiskOpts
	port  string // NVMe: its PCIe root port
}

var hotplugPorts = []string{"rp1", "rp2"}

func (m *Machine) blockNodes() ([]map[string]any, error) {
	var nodes []map[string]any
	err := m.QMP("query-named-block-nodes", qmp.Args{"flat": true}, &nodes)
	return nodes, err
}

// blockNode are the arguments of blockdev-add for test disk id's medium.
func blockNode(id, image string, o DiskOpts) qmp.Args {
	file := map[string]any{"driver": "file", "filename": image, "aio": "threads"}
	if o.Cache != nil {
		file = map[string]any{"driver": "nbd", "server": map[string]any{"type": "unix", "path": o.Cache.Socket}, "export": "disk"}
	}
	discard := "unmap"
	if o.NoDiscard {
		discard = "ignore"
	}
	return qmp.Args{"driver": "raw", "node-name": "n" + id, "read-only": o.ReadOnly,
		"discard": discard, "file": file, "cache": map[string]any{"direct": false}}
}

// device is the QOM path of the device that does test disk id's I/O.
func (d *Disk) device(id string) string {
	dev := "/machine/peripheral/d" + id
	if !d.Opts.NVMe {
		dev += "/d" + id + ".0/legacy[0]" // (the SCSI disk that usb-storage makes for itself has no id)
	}
	return dev
}

// freePort returns a PCIe hotplug port without a disk, or "".
func (m *Machine) freePort() string {
	for _, p := range hotplugPorts {
		if !slices.ContainsFunc(slices.Collect(maps.Values(m.disks)), func(d *Disk) bool { return d.port == p }) {
			return p
		}
	}
	return ""
}

// Attach hot-plugs image as test disk id: USB storage, or NVMe.
func (m *Machine) Attach(id, image string, o DiskOpts) error {
	if o.Sector == 0 {
		o.Sector = 512
	}
	if o.Phys == 0 {
		o.Phys = o.Sector
	}
	if o.Serial == "" {
		o.Serial = SerialOf(id)
	}
	if nodes, err := m.blockNodes(); err == nil {
		for _, n := range nodes {
			if n["node-name"] == "n"+id {
				_ = m.Detach(id) // left behind by an interrupted run
			}
		}
	}
	q, err := qmp.Dial(m.qmpSock())
	if err != nil {
		return err
	}
	defer q.Close()
	d := &Disk{Image: image, Opts: o}
	args := qmp.Args{"id": "d" + id, "drive": "n" + id, "serial": o.Serial, "logical_block_size": o.Sector,
		"physical_block_size": o.Phys}
	if o.NVMe {
		if d.port = m.freePort(); d.port == "" {
			return fmt.Errorf("no free PCIe hotplug port for %s", id)
		}
		args["driver"], args["bus"] = "nvme", d.port
	} else {
		args["driver"], args["bus"], args["removable"] = "usb-storage", "xhci.0", o.Removable
		if o.Cache != nil {
			args["write-cache"] = "on"
		}
	}
	if _, err := q.Cmd("blockdev-add", blockNode(id, image, o)); err != nil {
		return err
	}
	if _, err := q.Cmd("device_add", args); err != nil {
		_, _ = q.Cmd("blockdev-del", qmp.Args{"node-name": "n" + id})
		return err
	}
	m.disks[id] = d
	return nil
}

// ChangeMedium swaps the medium of test disk id (attached with Removable) for image, as
// someone does with the card in a card reader: the disk stays, nobody asks the guest.
func (m *Machine) ChangeMedium(id, image string) error {
	d := m.disks[id]
	if d == nil || !d.Opts.Removable {
		return fmt.Errorf("%s isn't a disk with removable media", id)
	}
	q, err := qmp.Dial(m.qmpSock())
	if err != nil {
		return err
	}
	defer q.Close()
	dev, node := d.device(id), "n"+id
	for _, step := range []struct {
		cmd  string
		args qmp.Args
	}{
		{"blockdev-open-tray", qmp.Args{"id": dev, "force": true}},
		{"blockdev-remove-medium", qmp.Args{"id": dev}},
		{"blockdev-del", qmp.Args{"node-name": node}},
		{"blockdev-add", blockNode(id, image, DiskOpts{})},
		{"blockdev-insert-medium", qmp.Args{"id": dev, "node-name": node}},
		{"blockdev-close-tray", qmp.Args{"id": dev}},
	} {
		if step.cmd == "blockdev-del" {
			time.Sleep(2 * time.Second) // nobody changes a card faster
		}
		if _, err := q.Cmd(step.cmd, step.args); err != nil {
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

// SerialOf is the serial number a test disk gets by default.
func SerialOf(id string) string {
	s := "WL" + strings.ToUpper(id)
	if len(s) > 20 {
		s = s[:20]
	}
	return s
}

// Detach unplugs test disk id (a surprise removal for the guest) and releases its image.
func (m *Machine) Detach(id string) (err error) {
	defer func() {
		// a disk whose QMP commands timed out stays listed for Recover's hang report (and
		// DetachAll); Recover forgets it
		var ne interface{ Timeout() bool }
		if err == nil || !errors.As(err, &ne) || !ne.Timeout() {
			delete(m.disks, id)
		}
	}()
	q, err := qmp.Dial(m.qmpSock())
	if err != nil {
		return err
	}
	defer q.Close()
	var qe *qmp.Error
	if _, err := q.Cmd("device_del", qmp.Args{"id": "d" + id}); err != nil && !(errors.As(err, &qe) && strings.Contains(qe.Desc, "not found")) {
		return err
	}
	wait.Until(30*time.Second, 500*time.Millisecond, func() bool {
		raw, err := q.Cmd("qom-list", qmp.Args{"path": "/machine/peripheral"})
		return err != nil || !strings.Contains(string(raw), `"d`+id+`"`)
	})
	return wait.Tries(10, time.Second, func() error {
		_, err := q.Cmd("blockdev-del", qmp.Args{"node-name": "n" + id})
		if errors.As(err, &qe) && strings.Contains(qe.Desc, "Failed to find node") {
			return nil
		}
		return err
	})
}

// DetachAll unplugs every test disk, including ones left behind by an interrupted run.
func (m *Machine) DetachAll() error {
	ids := map[string]bool{}
	for id := range m.disks {
		ids[id] = true
	}
	var devs []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := m.QMP("qom-list", qmp.Args{"path": "/machine/peripheral"}, &devs); err != nil {
		return err
	}
	for _, d := range devs {
		if strings.HasPrefix(d.Name, "d") && (strings.HasPrefix(d.Type, "child<usb-storage") || strings.HasPrefix(d.Type, "child<nvme")) {
			ids[d.Name[1:]] = true
		}
	}
	nodes, err := m.blockNodes()
	if err != nil {
		return err
	}
	for _, n := range nodes {
		name, _ := n["node-name"].(string)
		if strings.HasPrefix(name, "n") && n["drv"] == "raw" {
			ids[name[1:]] = true
		}
	}
	var errs []error
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		if err := m.Detach(id); err != nil {
			errs = append(errs, err)
		}
	}
	m.disks = map[string]*Disk{}
	return errors.Join(errs...)
}

// BlockStats are QEMU's I/O counters of a test disk.
type BlockStats struct {
	FlushOperations int64 `json:"flush_operations"`
	UnmapOperations int64 `json:"unmap_operations"`
	WrOperations    int64 `json:"wr_operations"`
}

// BlockStats returns the I/O counters of test disk id.
func (m *Machine) BlockStats(id string) (BlockStats, error) {
	var all []struct {
		Device   string     `json:"device"`
		QDev     string     `json:"qdev"`
		NodeName string     `json:"node-name"`
		Stats    BlockStats `json:"stats"`
	}
	if err := m.QMP("query-blockstats", nil, &all); err != nil {
		return BlockStats{}, err
	}
	for _, d := range all {
		if strings.Contains(d.QDev, "/d"+id+"/") || strings.HasSuffix(d.QDev, "/d"+id) || d.QDev == "d"+id || d.Device == "n"+id {
			return d.Stats, nil
		}
	}
	if err := m.QMP("query-blockstats", qmp.Args{"query-nodes": true}, &all); err != nil {
		return BlockStats{}, err
	}
	for _, d := range all {
		if d.NodeName == "n"+id {
			return d.Stats, nil
		}
	}
	return BlockStats{}, fmt.Errorf("no block stats for %s", id)
}
