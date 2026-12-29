// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package enc defines the interface for the encryption layer below a test volume.
//
// The filesystem tests use an enc.Layer without having to know whether the volume is on a plain
// disk ("none") or encrypted ("luks", or perhaps another driver in the future). Tests for
// encryption itself use an enc.Layer without a filesystem (fs = none).
//
// To add another encryption driver, implement Layer and register it. All filesystem tests then work
// with it unchanged.
package enc

import (
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"

	"volume-drivers.test/internal/common/registry"
)

// DefaultPassphrase is the passphrase used for the tests' containers.
const DefaultPassphrase = "correct horse battery 7"

// DiskRequest describes a disk image to create on the host for a volume.
type DiskRequest struct {
	WorkDir    string
	Name       string        // prefix for the filename, e.g. "F1_f1a"
	Size       int64         // size of the filesystem or payload in bytes
	DiskSector int           // logical sector size of the disk
	Label      string        // volume label
	HostMade   bool          // create the filesystem on the host using FS.Mkfs
	HostFiles  image.Files   // files to add when formatting on the host
	FS         fs.FileSystem // nil for raw block devices
	LUKSFormat luks.Format   // format of the container (only for the LUKS layer)
}

// PreparedDisk is a disk image created by Layer.PrepareDisk.
type PreparedDisk struct {
	Image      string          // path of the disk image on the host
	DiskSector int             // logical sector size
	Container  *luks.Container // nil if it doesn't use LUKS
	HeaderHash string          // SHA-256 of the metadata that mustn't change (e.g. the LUKS header)
}

// MountTarget specifies a disk in the guest and the drive letter to use.
type MountTarget struct {
	DiskNumber int
	Letter     string
	Label      string
	HostMade   bool
	Initialize bool // partition and format the disk if this is to be done by Windows
	FS         fs.FileSystem
}

// MountResult is the result of mounting a volume in the guest.
type MountResult struct {
	VolumeNumber int    // number assigned by the driver, e.g. the WinLUKS volume number
	Output       string // output of the command, for diagnostics and for checking which filesystem was recognized
}

// Left is what Cleanup has found.
type Left struct {
	Log      string // the driver's log
	Problems []string
	// Known is a problem in Windows itself. It doesn't count as one of the driver's in tests that
	// expect it, i.e. those that simulate low resources and those with KeepsNTFS. Windows has to be
	// restarted after it.
	Known string
}

// Layer is an encryption layer below a test volume.
type Layer interface {
	Name() string       // "none" or "luks"
	DriverName() string // name of the kernel driver for Driver Verifier, or "" for "none"
	IsEncrypted() bool  // false for "none", true for encryption drivers

	// CheckInstalled checks that the encryption driver is working in the VM.
	CheckInstalled(g *vm.Guest) error
	// Cleanup closes any encrypted volumes that are open, checks that the driver can be unloaded, and
	// looks for errors in its log.
	Cleanup(g *vm.Guest) Left

	// PrepareDisk creates the disk image on the host, encrypted if necessary.
	PrepareDisk(req DiskRequest) (*PreparedDisk, error)
	// Mount mounts the volume in the guest at target.Letter.
	Mount(g *vm.Guest, target MountTarget) (*MountResult, error)
	// Unmount flushes and dismounts the volume in the guest normally.
	Unmount(g *vm.Guest, target MountTarget) error

	// ExtractFS copies the filesystem to outPath on the host, decrypting it if necessary. If move is
	// set this frees the data in the disk image at the same time, leaving only the encryption header.
	ExtractFS(disk *PreparedDisk, outPath string, move bool) error
	// ReadFSRegion reads n bytes of plaintext at off of the filesystem on the host.
	ReadFSRegion(disk *PreparedDisk, off, n int64) ([]byte, error)
	// ReadFSSize returns the size of the filesystem in bytes.
	ReadFSSize(disk *PreparedDisk) (int64, error)
	// CheckIntegrity checks that the metadata of the layer (e.g. the LUKS header) hasn't been changed.
	CheckIntegrity(disk *PreparedDisk) error
}

var layers = registry.New[Layer]("encryption layer")

// Lookup returns the encryption layer with this name, ignoring case.
func Lookup(name string) (Layer, error) {
	return layers.Lookup(name)
}

// ListNames returns the names of all encryption layers in alphabetical order.
func ListNames() []string {
	return layers.ListNames()
}

// List returns all encryption layers sorted by name.
func List() []Layer {
	return layers.List()
}
