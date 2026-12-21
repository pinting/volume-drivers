// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package fs describes the file systems the suite can test on top of a volume. Each has a
// host side, made of Linux tools and readers that are independent of Windows (to make
// images and to check what Windows wrote), and a guest side: what Windows' format and
// chkdsk call it and how a healthy chkdsk reads.
//
// Adding a file system means implementing FileSystem and registering it; the file system
// tests then run on it unchanged (file systems Windows can't format are made on the host).
package fs

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// Caps are what a file system offers; tests that need a capability skip file systems
// without it.
type Caps struct {
	Journaled bool // metadata journaling: acknowledged operations survive a power cut
	ACLs      bool // security descriptors on files (access checks for other users)
	Streams   bool // named data streams
	Sparse    bool // sparse files (FSCTL_SET_ZERO_DATA deallocates)
	HostFiles bool // the host tools can put files into an image they make
	// PagingFiles: Windows can put a paging file on it (WinLUKS must refuse that)
	PagingFiles bool
	// Trim: Windows' driver sends TRIM for freed clusters on its own
	Trim bool
	// HostOnly: Windows can't format it or chkdsk it; volumes are made and checked on the host
	HostOnly bool
	// PartType: the MBR partition type plain disks use (0: 0x07, NTFS/exFAT)
	PartType byte
	// OwnVolumes: the driver finds its volumes and gives them drive letters by itself
	// (WinExt4's volume provider), so plain disks aren't given letters by the test: it
	// waits for the driver's volume and moves its letter
	OwnVolumes bool
	// SplitReplace: a power cut can stop a rename over an existing file halfway, the target
	// deleted and the source not renamed yet (NTFS's MoveFileEx(MOVEFILE_REPLACE_EXISTING),
	// even with MOVEFILE_WRITE_THROUGH: seen on plain disks, experiment X1 of 2026-12-08)
	SplitReplace bool
	// LazyFlush: FlushFileBuffers and write-through writes leave the metadata, and the disk's
	// cache, as they are (WinBtrfs 1.10.0: nothing is safe before its commit every 30 s)
	LazyFlush bool
	// MinSize: smaller volumes aren't tested; they are made this big instead
	MinSize int64
}

// FileSystem is a file system under test.
type FileSystem interface {
	Name() string       // lower-case id: ntfs, exfat, ext4, btrfs
	Windows() string    // what format /FS:, the CLI and Get-Volume call it: NTFS, exFAT, ext4
	DriverName() string // kernel driver binary name for Driver Verifier ("" for built-in Windows FSDs)
	Caps() Caps

	// Mkfs makes an image of size bytes on the host, with files in its root (if Caps.HostFiles).
	Mkfs(img string, size int64, label string, sector int, files image.Files) error
	// Check runs the host's consistency checker (read-only).
	Check(img string) (ok bool, output string, err error)
	// Read returns the files of an image as the host reads them (work: scratch directory).
	Read(img, work string) (image.Tree, error)
	// VerifyLayout checks the on-disk structures at both ends of a volume of size bytes
	// (for volumes too big to read whole: read gets byte ranges).
	VerifyLayout(read func(off, n int64) ([]byte, error), size int64, sector int) error
	// ChkdskTolerates says whether a read-only chkdsk that reported problems only reported
	// ones known to be harmless for an image made by the host tools; why: a log line.
	ChkdskTolerates(output string) (ok bool, why string)
}

// Driver is an optional interface implemented by third-party Windows file system drivers
// (WinExt4, WinBtrfs) that ship their own .sys/.inf, manage their own
// volume devices, and expose diagnostic logs and leak counters.
type Driver interface {
	FileSystem
	// DistDir returns the directory containing the driver's built .sys/.inf binaries.
	DistDir(repoRoot string) string
	// Deploy installs or updates the driver inside the test VM.
	Deploy(m *vm.Machine, repoRoot string) (string, error)
	// Cleanup verifies the driver holds no leaked mounts/devices/pool after disks are unplugged.
	Cleanup(g *vm.Guest, expectCorruption bool) (driverLog string, problems []string)
	// MountOwnVolume waits for the driver's auto-mounted volume on (disk, part) and assigns letter.
	MountOwnVolume(g *vm.Guest, disk, part int, letter string) error
	// UnmountOwnVolume cleanly dismounts the volume at letter, offlines disk, and waits for teardown.
	UnmountOwnVolume(g *vm.Guest, disk int, letter string) error
}

// TakeOffline locks and dismounts the volume at letter and takes its disk offline while still
// holding it (e4test offline: so that Windows can't mount it again in between), and waits for the
// drive letter to go. It is UnmountOwnVolume of the drivers that make their own volume devices.
func TakeOffline(g *vm.Guest, disk int, letter string) error {
	r, err := g.PS(fmt.Sprintf(`cmd /c "%s\e4test.exe offline %s %d 2>&1"; "RC=$LASTEXITCODE"`, g.ToolDir, letter, disk), 5*time.Minute)
	if err != nil {
		return err
	}
	if !strings.Contains(r.Stdout, "RC=0") || !strings.Contains(r.Stdout, "OFFLINE_OK") {
		return fmt.Errorf("dismounting %s: (disk %d) failed:\n%s", letter, disk, report.Tail(r.Stdout, 2000))
	}
	return g.WaitDriveGone(letter, time.Minute)
}

// OnDemand is an optional interface of a Driver that is deployed (and checked after each test)
// only in runs that test its file system.
type OnDemand interface {
	// Remove uninstalls the driver, if it's there, from a machine that is to test others.
	Remove(m *vm.Machine) error
}

// ErrNoHostFiles is returned by Mkfs when the host tools can't add files.
var ErrNoHostFiles = errors.New("the host tools can't put files into this file system")

var registry = map[string]FileSystem{}

// Register adds a FileSystem implementation to the global registry.
func Register(f FileSystem) { registry[f.Name()] = f }

// Lookup finds a file system by name (case-insensitive).
func Lookup(name string) (FileSystem, error) {
	f, ok := registry[strings.ToLower(name)]
	if !ok {
		return nil, fmt.Errorf("unknown file system %q (known: %s)", name, strings.Join(Names(), ", "))
	}
	return f, nil
}

// Names lists the registered file systems.
func Names() []string {
	var n []string
	for k := range registry {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// All returns every registered file system in name order.
func All() []FileSystem {
	names := Names()
	out := make([]FileSystem, 0, len(names))
	for _, n := range names {
		out = append(out, registry[n])
	}
	return out
}

// Drivers returns all registered file systems that implement Driver.
func Drivers() []Driver {
	var out []Driver
	for _, f := range All() {
		if d, ok := f.(Driver); ok {
			out = append(out, d)
		}
	}
	return out
}

// Recognized is how winluks.exe reports a volume it opened with this file system on it.
func Recognized(f FileSystem, openOutput string) bool {
	return strings.Contains(openOutput, f.Windows())
}

// lines tolerated in a read-only chkdsk of a healthy volume (any file system)
var chkdskCommon = []*regexp.Regexp{
	regexp.MustCompile(`^The type of the file system is \w+\.$`),
	regexp.MustCompile(`^Volume label is `),
	regexp.MustCompile(`^WARNING!  /F parameter not specified\.$`),
	regexp.MustCompile(`^Running CHKDSK in read-only mode\.$`),
	regexp.MustCompile(`^Total duration: `),
	regexp.MustCompile(`^CHKDSK_RC=3$`),
}

// ChkdskNormalLine reports whether line matches either a common chkdsk line or one of extra.
func ChkdskNormalLine(l string, extra []*regexp.Regexp) bool {
	for _, set := range [][]*regexp.Regexp{chkdskCommon, extra} {
		for _, re := range set {
			if re.MatchString(strings.TrimSpace(l)) {
				return true
			}
		}
	}
	return false
}
