// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package enc

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

// LUKS is the WinLUKS encryption layer.
type LUKS struct{}

func init() {
	layers.Register(LUKS{})
}

var luksLogProblems = regexp.MustCompile(`self-test FAILED|differs from software|leak`)

func (LUKS) Name() string {
	return "luks"
}

func (LUKS) DriverName() string {
	return "winluks.sys"
}

func (LUKS) IsEncrypted() bool {
	return true
}

// AllowRemovable sets whether WinLUKS opens containers on USB and removable disks, in the same way
// as "winluks install" with or without --allow-removable.
func AllowRemovable(g *vm.Guest, allow bool) error {
	value := 0

	if allow {
		value = 1
	}

	_, err := g.MustRunPS(fmt.Sprintf(`$k = 'HKLM:\SYSTEM\CurrentControlSet\Services\winluks\Parameters'
if (-not (Test-Path $k)) { New-Item $k | Out-Null }
Set-ItemProperty $k AllowRemovable %d -Type DWord`, value), time.Minute)

	return err
}

func (LUKS) CheckInstalled(g *vm.Guest) error {
	// opening the control device starts the driver, which begins by testing its ciphers
	code, out, err := g.Winluks("status", vm.WinluksOpts{Timeout: 2 * time.Minute})

	if err != nil || code != 0 {
		return fmt.Errorf("WinLUKS doesn't work (%d): %v: %s", code, err, out)
	}

	_, log, err := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute})

	if err != nil {
		return err
	}

	if luksLogProblems.MatchString(log) {
		return fmt.Errorf("WinLUKS's log: %s", log)
	}

	return nil
}

func (LUKS) PrepareDisk(req DiskRequest) (*PreparedDisk, error) {
	format := req.LUKSFormat

	if format.Version == 0 {
		format = luks.Default()
	}

	plain := ""

	if req.HostMade && req.FS != nil {
		plain = filepath.Join(req.WorkDir, req.Name+"_plain_payload.img")

		defer os.Remove(plain)

		if err := req.FS.Mkfs(plain, req.Size, fs.CutLabel(req.Label), format.EncSector(), req.HostFiles); err != nil {
			return nil, fmt.Errorf("failed to make the %s payload for %s: %w", req.FS.Windows(), req.Name, err)
		}
	}

	path := filepath.Join(req.WorkDir, req.Name+".luks")
	container, err := luks.Create(req.Name, path, []byte(DefaultPassphrase), format, req.Size, plain)

	if err != nil {
		return nil, fmt.Errorf("failed to create LUKS container %s: %w", req.Name, err)
	}

	hash, err := image.HashRegion(container.Path, 0, container.DataOffset)

	if err != nil {
		return nil, fmt.Errorf("failed to hash the LUKS header of %s: %w", req.Name, err)
	}

	return &PreparedDisk{
		Image:      container.Path,
		DiskSector: req.DiskSector,
		Container:  container,
		HeaderHash: hash,
	}, nil
}

func (LUKS) Mount(g *vm.Guest, target MountTarget) (*MountResult, error) {
	pass := DefaultPassphrase
	command := fmt.Sprintf("open disk%d --letter %s", target.DiskNumber, target.Letter)
	code, out, err := g.Winluks(command, vm.WinluksOpts{Passphrase: &pass})

	if err != nil {
		return nil, fmt.Errorf("winluks %s: %w", command, err)
	}

	if code != 0 {
		return nil, fmt.Errorf("winluks %s failed (rc=%d):\n%s", command, code, out)
	}

	number, ok := luks.ParseVolumeNumber(out)

	if !ok {
		return nil, fmt.Errorf("winluks %s produced no volume number:\n%s", command, out)
	}

	if target.Initialize && target.FS != nil {
		if err := initializeVolume(g, target, out); err != nil {
			return nil, err
		}
	}

	return &MountResult{VolumeNumber: number, Output: out}, nil
}

// initializeVolume formats a new volume that was just opened by WinLUKS. If this was done on the
// host, it checks that the filesystem is there.
func initializeVolume(g *vm.Guest, target MountTarget, openOutput string) error {
	if !target.HostMade {
		return FormatVolume(g, target.Letter, target.FS, target.Label)
	}

	if target.FS.Caps().OwnVolumes {
		if err := g.WaitDrive(target.Letter, 30*time.Second); err != nil {
			return fmt.Errorf("host-made %s wasn't mounted: %w", target.FS.Windows(), err)
		}

		return nil
	}

	if !fs.IsRecognized(target.FS, openOutput) {
		return fmt.Errorf("host-made %s was not recognized on disk %d:\n%s", target.FS.Windows(), target.DiskNumber, openOutput)
	}

	return nil
}

func (LUKS) Unmount(g *vm.Guest, target MountTarget) error {
	const inUse = 4 // exit code of winluks.exe

	command := "close " + target.Letter + ":"
	code, out, err := g.Winluks(command, vm.WinluksOpts{})

	if err == nil && code == inUse {
		// Defender or the indexer might still have files open from when the volume appeared (we've seen
		// this for all files of a damaged Btrfs volume). A user would try again a bit later.
		logHandles(g, target.Letter)

		start := time.Now()

		wait.Until(time.Minute, time.Second, func() bool {
			code, out, err = g.Winluks(command, vm.WinluksOpts{})

			return err != nil || code != inUse
		})

		if err == nil && code == 0 {
			report.Logf("winluks %s in use at first, closed %.0f s later", command, time.Since(start).Seconds())
		}
	}

	if err != nil || code == 0 {
		return err
	}

	// the driver's log gives the reason, e.g. the status of FSCTL_LOCK_VOLUME
	_, log, _ := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute})

	return fmt.Errorf("winluks %s failed (rc=%d):\n%s\nWinLUKS driver log, last lines:\n%s", command, code, out, report.Tail(log, 800))
}

func logHandles(g *vm.Guest, letter string) {
	handles := g.ReadOutput(fmt.Sprintf(`%s %s:\ 2>&1 | Select-Object -First 12`, vm.Handles, letter), time.Minute)

	if handles = strings.TrimSpace(handles); handles != "" {
		report.Logf("%s: is in use; handles:\n%s", letter, handles)
	}
}

func (LUKS) ExtractFS(disk *PreparedDisk, outPath string, move bool) error {
	if move {
		return disk.Container.MoveTo(outPath)
	}

	return disk.Container.DecryptTo(outPath, "", 0)
}

func (LUKS) ReadFSRegion(disk *PreparedDisk, off, n int64) ([]byte, error) {
	return disk.Container.DecryptRegion(off, n, "", 0)
}

func (LUKS) ReadFSSize(disk *PreparedDisk) (int64, error) {
	return disk.Container.PayloadSize, nil
}

func (LUKS) CheckIntegrity(disk *PreparedDisk) error {
	if disk.Container == nil || disk.HeaderHash == "" {
		return nil
	}

	got, err := image.HashRegion(disk.Container.Path, 0, disk.Container.DataOffset)

	if err != nil {
		return fmt.Errorf("hashing LUKS header %s: %w", disk.Container.Name, err)
	}

	if got != disk.HeaderHash {
		return fmt.Errorf("LUKS header changed on %s", disk.Container.Name)
	}

	return nil
}
