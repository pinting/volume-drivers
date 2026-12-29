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

// None is the layer without any encryption, which is a plain disk with an MBR.
type None struct{}

func init() {
	layers.Register(None{})
}

const plainPartitionStart = image.MiB

func (None) Name() string {
	return "none"
}

func (None) DriverName() string {
	return ""
}

func (None) IsEncrypted() bool {
	return false
}

func (None) CheckInstalled(*vm.Guest) error {
	return nil
}

func (None) Cleanup(*vm.Guest) Left {
	return Left{}
}

func (None) CheckIntegrity(*PreparedDisk) error {
	return nil
}

func (None) PrepareDisk(req DiskRequest) (*PreparedDisk, error) {
	disk := &PreparedDisk{
		Image:      filepath.Join(req.WorkDir, req.Name+"_plain.img"),
		DiskSector: req.DiskSector,
	}

	size := req.Size + 2*plainPartitionStart

	if !req.HostMade || req.FS == nil {
		if err := image.CreateSparse(disk.Image, size); err != nil {
			return nil, fmt.Errorf("failed to create a sparse plain disk: %w", err)
		}

		return disk, nil
	}

	content := filepath.Join(req.WorkDir, req.Name+"_part.img")

	defer os.Remove(content)

	if err := req.FS.Mkfs(content, req.Size, req.Label, req.DiskSector, req.HostFiles); err != nil {
		return nil, fmt.Errorf("failed to make %s on the host: %w", req.FS.Windows(), err)
	}

	part := image.Part{
		Source: content,
		Size:   req.Size,
		MBR:    cmp.Or(req.FS.Caps().PartType, 0x07),
	}

	if _, err := image.CreateMBRDisk(disk.Image, []image.Part{part}, size, req.DiskSector); err != nil {
		return nil, fmt.Errorf("failed to put %s on an MBR disk: %w", req.FS.Windows(), err)
	}

	return disk, nil
}

func (None) Mount(g *vm.Guest, target MountTarget) (*MountResult, error) {
	mount := mountPartition

	if target.Initialize && !target.HostMade {
		mount = initializeDisk
	} else if driver := getVolumeDriver(target.FS); driver != nil {
		mount = func(g *vm.Guest, target MountTarget) error {
			return driver.MountOwnVolume(g, target.DiskNumber, 1, target.Letter)
		}
	}

	if err := mount(g, target); err != nil {
		return nil, err
	}

	return &MountResult{}, nil
}

// initializeDisk partitions an empty disk and makes Windows format it.
func initializeDisk(g *vm.Guest, target MountTarget) error {
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Get-Disk -Number %d | Initialize-Disk -PartitionStyle MBR -PassThru |
    New-Partition -UseMaximumSize -DriveLetter %s | Out-Null
`, target.DiskNumber, target.Letter)

	if _, err := g.MustRunPS(script, 10*time.Minute); err != nil {
		return fmt.Errorf("failed to initialize MBR disk %d: %w", target.DiskNumber, err)
	}

	return FormatVolume(g, target.Letter, target.FS, target.Label)
}

// mountPartition assigns a drive letter to the partition of a disk.
func mountPartition(g *vm.Guest, target MountTarget) error {
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Set-Disk -Number %[1]d -IsOffline $false -ErrorAction SilentlyContinue
$part = Get-Partition -DiskNumber %[1]d -PartitionNumber 1
if ($part.DriveLetter -ne '%[2]s') {
    $part | Set-Partition -NewDriveLetter %[2]s
}
`, target.DiskNumber, target.Letter)

	_, err := g.MustRunPS(script, 5*time.Minute)

	if err == nil {
		err = g.WaitDrive(target.Letter, 30*time.Second)
	}

	if err != nil {
		return fmt.Errorf("failed to mount plain disk %d at %s:: %w", target.DiskNumber, target.Letter, err)
	}

	return nil
}

// exfatTimer is how long after the last write exFAT might still have a timer running.
const exfatTimer = 7 * time.Second

func (None) Unmount(g *vm.Guest, target MountTarget) error {
	if drv := getVolumeDriver(target.FS); drv != nil {
		return drv.UnmountOwnVolume(g, target.DiskNumber, target.Letter)
	}

	if target.FS != nil && target.FS.Name() == "exfat" && target.Letter != "" {
		// When Windows' exFAT driver writes something, it sets a timer for marking the volume as clean a
		// few seconds later. It doesn't cancel this if the volume is removed, and Windows crashes (0xA in
		// nt!KiTimerExpiration because of a timer in freed memory). This also happens without any of our
		// drivers. So wait for the timer first, and then dismount the volume like "Eject" does.
		time.Sleep(exfatTimer)

		if _, err := g.MustRunPS(fmt.Sprintf("fsutil volume dismount %s: | Out-Null", target.Letter), 5*time.Minute); err != nil {
			return err
		}
	}

	_, err := g.MustRunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", target.DiskNumber), 5*time.Minute)

	return err
}

func (None) ExtractFS(disk *PreparedDisk, outPath string, move bool) error {
	off, size, err := image.FindMBRPartition(disk.Image, 1, disk.DiskSector)

	if err != nil {
		return fmt.Errorf("reading MBR partition table: %w", err)
	}

	if move {
		return image.MoveRegion(disk.Image, off, outPath, 0, size)
	}

	return image.CopyRegion(disk.Image, off, outPath, 0, size, true)
}

func (None) ReadFSRegion(disk *PreparedDisk, off, n int64) ([]byte, error) {
	partOff, _, err := image.FindMBRPartition(disk.Image, 1, disk.DiskSector)

	if err != nil {
		return nil, err
	}

	return image.ReadAt(disk.Image, partOff+off, n)
}

func (None) ReadFSSize(disk *PreparedDisk) (int64, error) {
	_, size, err := image.FindMBRPartition(disk.Image, 1, disk.DiskSector)

	return size, err
}

// FormatVolume makes Windows format a volume.
func FormatVolume(g *vm.Guest, letter string, fsys fs.FileSystem, label string) error {
	command := fmt.Sprintf(`format %s: /FS:%s /Q /Y /V:%s 2>&1 | Out-String`, letter, fsys.Windows(), label)
	code, out, err := g.Run(command, 30*time.Minute)

	if err != nil {
		return err
	}

	if code != 0 {
		return fmt.Errorf("format %s: as %s failed (%d):\n%s", letter, fsys.Windows(), code, report.Tail(out, 2000))
	}

	return nil
}

// getVolumeDriver returns the driver if a filesystem's driver creates its own volumes and assigns
// drive letters to them, or nil.
func getVolumeDriver(f fs.FileSystem) fs.Driver {
	if f == nil || !f.Caps().OwnVolumes {
		return nil
	}

	driver, _ := f.(fs.Driver)

	return driver
}
