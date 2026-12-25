// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
)

// WaitDrive waits until a file system answers at a drive letter.
func (g *Guest) WaitDrive(letter string, timeout time.Duration) error {
	return g.waitDrive(letter, timeout, "-not (Test-Path $d)", "no file system at "+letter+":")
}

// WaitDriveGone waits until nothing answers at a drive letter any more.
func (g *Guest) WaitDriveGone(letter string, timeout time.Duration) error {
	return g.waitDrive(letter, timeout, "Test-Path $d", letter+": is still there")
}

func (g *Guest) waitDrive(letter string, timeout time.Duration, waiting, problem string) error {
	r, err := g.RunPS(fmt.Sprintf(`$d = '%s:\'
for ($i = 0; $i -lt %d -and (%[3]s); $i++) { Start-Sleep -Milliseconds 100 }
if (%[3]s) { 'NO' } else { 'YES' }`, letter, int(timeout.Milliseconds()/100), waiting), timeout+5*time.Minute)

	if err != nil {
		return err
	}

	if !strings.Contains(r.Stdout, "YES") {
		return fmt.Errorf("%s after %s", problem, timeout)
	}

	return nil
}

// WaitDisk waits for a disk with the serial number to show up; returns its disk number.
func (g *Guest) WaitDisk(serial string, timeout time.Duration) (int, error) {
	number, found := 0, false

	wait.Until(timeout, 250*time.Millisecond, func() bool {
		number, found = g.findDisk(serial)

		return found
	})

	if !found {
		return 0, fmt.Errorf("disk %s didn't appear in the guest", serial)
	}

	return number, nil
}

// WaitDiskGone waits for a disk to disappear.
func (g *Guest) WaitDiskGone(serial string, timeout time.Duration) error {
	gone := wait.Until(timeout, 250*time.Millisecond, func() bool {
		// (an answer, not the lack of one: a guest that doesn't answer still has the disk)
		return strings.TrimSpace(g.ReadOutput(fmt.Sprintf("@(Get-Disk | Where-Object SerialNumber -like '*%s*').Count", serial), time.Minute)) == "0"
	})

	if !gone {
		return fmt.Errorf("disk %s is still there after %s", serial, timeout)
	}

	return nil
}

func (g *Guest) findDisk(serial string) (int, bool) {
	out := g.ReadOutput(fmt.Sprintf("(Get-Disk | Where-Object { $_.SerialNumber -like '*%s*' } | Select-Object -First 1).Number", serial), time.Minute)
	n, err := strconv.Atoi(strings.TrimSpace(out))

	return n, err == nil
}

// EnableWriteCache: Windows turns the device write cache off on USB disks ("quick
// removal"). This sets the "better performance" policy for the disk and restarts it, so
// writes really sit in the (volatile-cache) disk's cache until flushed.
func (g *Guest) EnableWriteCache(serial string) error {
	out, err := g.MustRunPS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$d = Get-PnpDevice -Class DiskDrive -PresentOnly | Where-Object InstanceId -like '*%[1]s*' | Select-Object -First 1
if (-not $d) { throw 'disk not found' }
$k = "HKLM:\SYSTEM\CurrentControlSet\Enum\$($d.InstanceId)\Device Parameters\Disk"
New-Item -Path $k -Force | Out-Null
Set-ItemProperty -Path $k -Name UserWriteCacheSetting -Value 1 -Type DWord
Set-ItemProperty -Path $k -Name CacheIsPowerProtected -Value 0 -Type DWord
pnputil /restart-device $d.InstanceId | Out-Null
$ErrorActionPreference = 'Continue'
for ($i = 0; $i -lt 60; $i++) {   # (the disk is away for a moment)
    Start-Sleep -Milliseconds 500
    $p = Get-PhysicalDisk | Where-Object SerialNumber -like '*%[1]s*' | Get-StorageAdvancedProperty 2>$null
    if ($p.IsDeviceCacheEnabled) { 'CACHE=True'; break }
}`, serial), 2*time.Minute)

	if err == nil && !strings.Contains(out, "CACHE=True") {
		err = errors.New("it stays off")
	}

	if err != nil {
		return fmt.Errorf("enabling the write cache of %s: %w", serial, err)
	}

	return nil
}
