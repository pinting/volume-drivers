// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package enc defines the pluggable encryption / block layer under a test volume.
//
// Every file system test runs against an enc.Layer without knowing whether the volume sits
// on a plain disk ("none") or an encryption driver ("luks", or a future driver). Pure
// encryption tests run against an enc.Layer with no file system (fs = none).
//
// Adding a new encryption driver means implementing Layer and registering it; every file
// system test then works on top of it unchanged.
package enc

import (
	"fmt"
	"sort"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

// DefaultPassphrase is the standard passphrase used by integration test containers.
const DefaultPassphrase = "correct horse battery 7"

// DiskRequest describes a host-side disk image to prepare for a volume.
type DiskRequest struct {
	WorkDir    string
	Name       string        // base filename prefix (e.g. "F1_f1a")
	Size       int64         // file system / payload size in bytes
	DiskSector int           // disk logical sector size
	Label      string        // volume label
	HostMade   bool          // create the file system on the host via FS.Mkfs
	HostFiles  image.Files   // files to populate during host-side Mkfs
	FS         fs.FileSystem // nil for raw block disks
	LUKSFormat luks.Format   // encryption format options (used by LUKS layer)
}

// PreparedDisk holds the host-side disk image created by Layer.PrepareDisk.
type PreparedDisk struct {
	Image      string          // host path to the disk image attached to QEMU
	DiskSector int             // logical sector size
	Container  *luks.Container // non-nil for LUKS-backed disks
	HeaderHash string          // SHA-256 of protected metadata region (e.g. LUKS header)
}

// MountTarget identifies an attached guest disk and desired drive letter.
type MountTarget struct {
	DiskNumber int
	Letter     string
	Label      string
	HostMade   bool
	Initialize bool // first-time partition/format for Windows-formatted disks
	FS         fs.FileSystem
}

// MountResult reports details from mounting a volume in the guest.
type MountResult struct {
	VolumeNumber int    // driver-assigned volume index (e.g. WinLUKS volume number)
	Output       string // CLI output for diagnostics / FS recognition checks
}

// Left is what Cleanup found.
type Left struct {
	Log      string // the driver's
	Problems []string
	// Known is a problem of Windows' own under the low-resources simulation, which isn't one of the driver's then.
	// Windows has to start anew after it.
	Known string
}

// Layer is a pluggable block / encryption layer under a test volume.
type Layer interface {
	Name() string       // canonical name: "none", "luks"
	DriverName() string // kernel driver name for Driver Verifier ("" for "none")
	Encrypted() bool    // false for "none", true for encryption drivers

	// Installed checks that the encryption driver works in the test VM.
	Installed(g *vm.Guest) error
	// Cleanup closes any open encrypted volumes, checks that the idle driver unloads,
	// and scans its diagnostic log for errors.
	Cleanup(g *vm.Guest) Left

	// PrepareDisk builds the host-side disk image (plain or encrypted).
	PrepareDisk(req DiskRequest) (*PreparedDisk, error)
	// Mount makes the volume available at target.Letter inside the guest.
	Mount(g *vm.Guest, target MountTarget) (*MountResult, error)
	// Unmount cleanly flushes and dismounts the volume from the guest.
	Unmount(g *vm.Guest, target MountTarget) error

	// ExtractFS copies/decrypts the plaintext file system image to outPath on the host.
	// move frees the data in the disk's image as it goes: only the encryption's header is left there.
	ExtractFS(disk *PreparedDisk, outPath string, move bool) error
	// ReadFSRegion reads n plaintext bytes at offset off of the file system on the host.
	ReadFSRegion(disk *PreparedDisk, off, n int64) ([]byte, error)
	// FSSize returns the file system's usable byte size.
	FSSize(disk *PreparedDisk) (int64, error)
	// CheckIntegrity verifies layer metadata (e.g. LUKS header) was not modified.
	CheckIntegrity(disk *PreparedDisk) error
}

var registry = map[string]Layer{}

func register(l Layer) {
	registry[l.Name()] = l
}

// Lookup finds a registered encryption layer by name (case-insensitive).
func Lookup(name string) (Layer, error) {
	l, ok := registry[strings.ToLower(name)]

	if !ok {
		return nil, fmt.Errorf("unknown encryption layer %q (known: %s)", name, strings.Join(Names(), ", "))
	}

	return l, nil
}

// Names returns all registered encryption layer names in sorted order.
func Names() []string {
	out := make([]string, 0, len(registry))

	for k := range registry {
		out = append(out, k)
	}

	sort.Strings(out)

	return out
}

// All returns all registered encryption layers in sorted name order.
func All() []Layer {
	names := Names()
	out := make([]Layer, 0, len(names))

	for _, n := range names {
		out = append(out, registry[n])
	}

	return out
}
