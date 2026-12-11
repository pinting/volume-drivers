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

	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/luks"
	"volume-drivers.test/internal/runtime/vm"
)

// DefaultPassphrase is the standard passphrase used by integration test containers.
const DefaultPassphrase = "correct horse battery 7"

// DiskRequest describes a host-side disk image to prepare for a volume.
type DiskRequest struct {
	WorkDir    string
	Name       string        // base filename prefix (e.g. "F1_f1a")
	Size       int64         // file system / payload size in bytes
	DiskSector int           // disk logical sector size (default 512)
	Label      string        // volume label
	HostMade   bool          // create the file system on the host via FS.Mkfs
	HostFiles  image.Files   // files to populate during host-side Mkfs
	FS         fs.FileSystem // nil for raw block disks
	LUKSFormat luks.Format   // encryption format options (used by LUKS layer)
	Passphrase string        // container passphrase (defaults to DefaultPassphrase)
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
	Passphrase string
}

// MountResult reports details from mounting a volume in the guest.
type MountResult struct {
	VolumeNumber int    // driver-assigned volume index (e.g. WinLUKS volume number)
	Output       string // CLI output for diagnostics / FS recognition checks
}

// Layer is a pluggable block / encryption layer under a test volume.
type Layer interface {
	Name() string       // canonical name: "none", "luks"
	DriverName() string // kernel driver name for Driver Verifier ("" for "none")
	Encrypted() bool    // false for "none", true for encryption drivers

	// DistDir returns the directory with built driver binaries ("" if none).
	DistDir(repoRoot string) string
	// Deploy installs/reloads the encryption driver inside the guest VM.
	Deploy(m *vm.Machine, repoRoot string) (string, error)
	// Cleanup closes any open encrypted volumes, checks that the idle driver unloads,
	// and scans its diagnostic log for errors.
	Cleanup(g *vm.Guest, fsys fs.FileSystem) (driverLog string, problems []string)

	// PrepareDisk builds the host-side disk image (plain or encrypted).
	PrepareDisk(req DiskRequest) (*PreparedDisk, error)
	// Mount makes the volume available at target.Letter inside the guest.
	Mount(g *vm.Guest, target MountTarget) (*MountResult, error)
	// Unmount cleanly flushes and dismounts the volume from the guest.
	Unmount(g *vm.Guest, target MountTarget) error

	// ExtractFS copies/decrypts the plaintext file system image to outPath on the host.
	ExtractFS(disk *PreparedDisk, outPath string) error
	// ReadFSRegion reads n plaintext bytes at offset off of the file system on the host.
	ReadFSRegion(disk *PreparedDisk, off, n int64) ([]byte, error)
	// FSSize returns the file system's usable byte size.
	FSSize(disk *PreparedDisk) (int64, error)
	// CheckIntegrity verifies layer metadata (e.g. LUKS header) was not modified.
	CheckIntegrity(disk *PreparedDisk) error
}

var (
	registry = map[string]Layer{}
	aliases  = map[string]string{
		"plain": "none",
	}
)

func register(l Layer) { registry[l.Name()] = l }

// Normalize resolves aliases (e.g. "plain" -> "none") and lower-cases name.
func Normalize(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if canon, ok := aliases[n]; ok {
		return canon
	}
	return n
}

// Lookup finds a registered encryption layer by name or alias.
func Lookup(name string) (Layer, error) {
	canon := Normalize(name)
	l, ok := registry[canon]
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
