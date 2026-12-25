// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package enc

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
)

// None is the pass-through block layer with no encryption: a plain MBR-partitioned disk.
type None struct{}

func init() { register(None{}) }

const plainPartitionStart = image.MiB

func (None) Name() string                       { return "none" }
func (None) DriverName() string                 { return "" }
func (None) Encrypted() bool                    { return false }
func (None) Installed(*vm.Guest) error          { return nil }
func (None) Cleanup(*vm.Guest) Left             { return Left{} }
func (None) CheckIntegrity(*PreparedDisk) error { return nil }

func (None) PrepareDisk(req DiskRequest) (*PreparedDisk, error) {
	disk := &PreparedDisk{Image: filepath.Join(req.WorkDir, req.Name+"_plain.img"), DiskSector: req.DiskSector}
	size := req.Size + 2*plainPartitionStart
	if !req.HostMade || req.FS == nil {
		if err := image.Sparse(disk.Image, size); err != nil {
			return nil, fmt.Errorf("creating sparse plain disk: %w", err)
		}
		return disk, nil
	}
	part := filepath.Join(req.WorkDir, req.Name+"_part.img")
	defer os.Remove(part)
	if err := req.FS.Mkfs(part, req.Size, req.Label, req.DiskSector, req.HostFiles); err != nil {
		return nil, fmt.Errorf("making %s on host: %w", req.FS.Windows(), err)
	}
	partType := cmp.Or(req.FS.Caps().PartType, 0x07)
	if _, err := image.MBRDisk(disk.Image, []image.Part{{Source: part, Size: req.Size, MBR: partType}}, size, req.DiskSector); err != nil {
		return nil, fmt.Errorf("wrapping %s in MBR disk: %w", req.FS.Windows(), err)
	}
	return disk, nil
}

// ownVolumes returns the driver that makes a file system's volumes and gives them drive letters itself, or nil.
func ownVolumes(f fs.FileSystem) fs.Driver {
	if f == nil || !f.Caps().OwnVolumes {
		return nil
	}
	d, _ := f.(fs.Driver)
	return d
}

func (None) Mount(g *vm.Guest, target MountTarget) (*MountResult, error) {
	if target.Initialize && !target.HostMade {
		script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Get-Disk -Number %d | Initialize-Disk -PartitionStyle MBR -PassThru |
    New-Partition -UseMaximumSize -DriveLetter %s | Out-Null
`, target.DiskNumber, target.Letter)
		if _, err := g.MustPS(script, 10*time.Minute); err != nil {
			return nil, fmt.Errorf("initializing MBR disk %d: %w", target.DiskNumber, err)
		}
		if err := FormatVolume(g, target.Letter, target.FS, target.Label); err != nil {
			return nil, err
		}
		return &MountResult{}, nil
	}

	if drv := ownVolumes(target.FS); drv != nil {
		if err := drv.MountOwnVolume(g, target.DiskNumber, 1, target.Letter); err != nil {
			return nil, err
		}
		return &MountResult{}, nil
	}

	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Set-Disk -Number %[1]d -IsOffline $false -ErrorAction SilentlyContinue
$part = Get-Partition -DiskNumber %[1]d -PartitionNumber 1
if ($part.DriveLetter -ne '%[2]s') {
    $part | Set-Partition -NewDriveLetter %[2]s
}
`, target.DiskNumber, target.Letter)
	_, err := g.MustPS(script, 5*time.Minute)
	if err == nil {
		err = g.WaitDrive(target.Letter, 30*time.Second)
	}
	if err != nil {
		return nil, fmt.Errorf("mounting plain disk %d at %s:: %w", target.DiskNumber, target.Letter, err)
	}
	return &MountResult{}, nil
}

// exfatTimer is how long exFAT needs after the last write until it has no timer any more.
const exfatTimer = 7 * time.Second

func (None) Unmount(g *vm.Guest, target MountTarget) error {
	if drv := ownVolumes(target.FS); drv != nil {
		return drv.UnmountOwnVolume(g, target.DiskNumber, target.Letter)
	}
	if target.FS != nil && target.FS.Name() == "exfat" && target.Letter != "" {
		// Windows' exFAT driver sets a timer when it writes, to mark the volume clean a few seconds later, and doesn't
		// cancel it when the volume goes: Windows crashes (0xA in nt!KiTimerExpiration, a timer in a freed block), also
		// without any driver of ours. So let it go off first, then dismount the volume, as a user's "eject" does.
		time.Sleep(exfatTimer)
		if _, err := g.MustPS(fmt.Sprintf("fsutil volume dismount %s: | Out-Null", target.Letter), 5*time.Minute); err != nil {
			return err
		}
	}
	_, err := g.MustPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", target.DiskNumber), 5*time.Minute)
	return err
}

func (None) ExtractFS(disk *PreparedDisk, outPath string, move bool) error {
	off, size, err := image.MBRPartition(disk.Image, 1, disk.DiskSector)
	if err != nil {
		return fmt.Errorf("reading MBR partition table: %w", err)
	}
	if move {
		return image.MoveRegion(disk.Image, off, outPath, 0, size)
	}
	return image.CopyRegion(disk.Image, off, outPath, 0, size, true)
}

func (None) ReadFSRegion(disk *PreparedDisk, off, n int64) ([]byte, error) {
	partOff, _, err := image.MBRPartition(disk.Image, 1, disk.DiskSector)
	if err != nil {
		return nil, err
	}
	return image.ReadAt(disk.Image, partOff+off, n)
}

func (None) FSSize(disk *PreparedDisk) (int64, error) {
	_, size, err := image.MBRPartition(disk.Image, 1, disk.DiskSector)
	return size, err
}

// FormatVolume has Windows format letter: with a file system.
func FormatVolume(g *vm.Guest, letter string, fsys fs.FileSystem, label string) error {
	rc, out, err := g.Run(fmt.Sprintf(`format %s: /FS:%s /Q /Y /V:%s 2>&1 | Out-String`, letter, fsys.Windows(), label), 30*time.Minute)
	if err != nil {
		return err
	}
	if rc != 0 {
		return fmt.Errorf("format %s: as %s failed (%d):\n%s", letter, fsys.Windows(), rc, report.Tail(out, 2000))
	}
	return nil
}
