// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package fs defines the interface for the filesystems that can be tested on a volume. The part for
// the host uses Linux tools and readers that are independent of Windows, for creating images and
// for checking what Windows has written. The part for the guest is the filesystem's name in
// Windows' format and chkdsk, and the normal output of chkdsk.
//
// To add another filesystem, implement FileSystem and register it. All filesystem tests then work
// with it unchanged. If Windows can't format it, volumes are created on the host.
package fs

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/registry"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// Caps describes what a filesystem supports. Tests that need a feature are skipped for filesystems
// without it.
type Caps struct {
	Journaled bool // acknowledged operations survive a power cut, because of a journal for metadata or copy on write
	ACLs      bool // security descriptors for files, so that access by other users can be denied
	Streams   bool // named data streams
	Sparse    bool // sparse files, for which FSCTL_SET_ZERO_DATA frees space
	HostFiles bool // the host's tools can add files when creating an image
	// PagingFiles means that Windows can create a paging file on it, which WinLUKS has to refuse.
	PagingFiles bool
	// Trim means that Windows' driver sends a TRIM for freed clusters by itself.
	Trim bool
	// HostOnly means that Windows can't format it or run chkdsk on it, so volumes are created and
	// checked on the host.
	HostOnly bool
	// PartType is the MBR partition type for plain disks, with 0 meaning 0x07 (NTFS and exFAT).
	PartType byte
	// OwnVolumes means that the driver finds its volumes and assigns drive letters by itself, like
	// WinExt4's volume provider. For plain disks the test then doesn't assign a letter, but waits for
	// the driver's volume and changes its letter.
	OwnVolumes bool
	// SplitReplace means that a power cut while replacing a file by renaming can leave this half done,
	// with the target deleted and the source not renamed yet. For NTFS this happens with
	// MoveFileEx(MOVEFILE_REPLACE_EXISTING), even if MOVEFILE_WRITE_THROUGH is used, as seen on plain
	// disks in experiment X1 on 2026-12-08.
	SplitReplace bool
	// MinSize is the minimum size of a volume. If a test asks for a smaller one it gets this size
	// instead.
	MinSize int64
}

// FileSystem is a filesystem to be tested.
type FileSystem interface {
	Name() string       // ID in lower case: ntfs, exfat, ext4, btrfs
	Windows() string    // name used by format /FS:, winluks.exe and Get-Volume: NTFS, exFAT, ext4
	DriverName() string // name of the kernel driver for Driver Verifier, or "" if it's part of Windows
	Caps() Caps

	// Mkfs creates an image of this size in bytes on the host, with files in its root directory (if
	// Caps.HostFiles is set).
	Mkfs(img string, size int64, label string, sector int, files image.Files) error
	// Check runs the host's tool for checking the filesystem (read-only).
	Check(img string) (ok bool, output string, err error)
	// ReadFiles returns the files in an image as seen by the host. work is a directory for temporary
	// files.
	ReadFiles(img, work string) (image.Tree, error)
	// VerifyLayout checks the on-disk structures at both ends of a volume of this size in bytes. It
	// uses read for this, as some volumes are too large to be read completely.
	VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error
	// ToleratesChkdsk returns whether the problems reported by a read-only chkdsk are only ones known
	// to be harmless for an image created by the host's tools. why is a message for the log.
	ToleratesChkdsk(output string) (ok bool, why string)
}

// Driver is implemented by filesystems that have their own Windows driver (WinExt4, WinBtrfs),
// which creates its own volume devices, and has a log and counters for finding leaks.
type Driver interface {
	FileSystem
	// CheckInstalled checks that the driver is running in the VM.
	CheckInstalled(g *vm.Guest) error
	// Cleanup checks that the driver hasn't leaked any mounts, devices or pool memory after the disks
	// have been unplugged.
	Cleanup(g *vm.Guest, expectCorruption bool) (driverLog string, problems []string)
	// MountOwnVolume waits until the driver has mounted the volume on this partition, and assigns the
	// drive letter.
	MountOwnVolume(g *vm.Guest, disk, part int, letter string) error
	// UnmountOwnVolume dismounts the volume normally, takes the disk offline, and waits until the
	// driver has removed the volume.
	UnmountOwnVolume(g *vm.Guest, disk int, letter string) error
}

// TakeOffline locks and dismounts the volume, takes its disk offline while still holding the lock,
// and waits until the drive letter is gone. It uses e4test offline for this, so that Windows can't
// mount the volume again in between. This is the implementation of UnmountOwnVolume for drivers
// that create their own volume devices.
func TakeOffline(g *vm.Guest, disk int, letter string) error {
	rc, out, err := g.Run(fmt.Sprintf(`cmd /c "%s\e4test.exe offline %s %d 2>&1"`, g.ToolDir, letter, disk), 5*time.Minute)

	if err != nil {
		return err
	}

	if rc != 0 || !strings.Contains(out, "OFFLINE_OK") {
		return fmt.Errorf("dismounting %s: (disk %d) failed (%d):\n%s", letter, disk, rc, report.Tail(out, 2000))
	}

	return g.WaitDriveGone(letter, time.Minute)
}

// ErrNoHostFiles is returned by Mkfs if the host's tools can't add files.
var ErrNoHostFiles = errors.New("the host tools can't put files into this file system")

var registered = registry.New[FileSystem]("file system")

// Register adds a filesystem to be tested.
func Register(f FileSystem) {
	registered.Register(f)
}

// Lookup returns the filesystem with this name, ignoring case.
func Lookup(name string) (FileSystem, error) {
	return registered.Lookup(name)
}

// ListNames returns the names of all filesystems in alphabetical order.
func ListNames() []string {
	return registered.ListNames()
}

// List returns all filesystems sorted by name.
func List() []FileSystem {
	return registered.List()
}

// ListDrivers returns all filesystems that implement Driver.
func ListDrivers() []Driver {
	var drivers []Driver

	for _, f := range List() {
		if driver, ok := f.(Driver); ok {
			drivers = append(drivers, driver)
		}
	}

	return drivers
}

// CutLabel truncates a volume label to 11 characters, which works for all filesystems.
func CutLabel(s string) string {
	return s[:min(len(s), 11)]
}

// IsRecognized returns whether winluks.exe has reported this filesystem for the volume it opened.
func IsRecognized(f FileSystem, openOutput string) bool {
	return strings.Contains(openOutput, f.Windows())
}
