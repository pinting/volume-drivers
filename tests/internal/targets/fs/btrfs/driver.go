// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
)

// Compile-time checks.
var (
	_ fs.Driver   = Btrfs{}
	_ fs.OnDemand = Btrfs{}
)

// guestDir is where the installer is put in the guest (it installs to C:\opt\winbtrfs).
const guestDir = `C:\winbtrfs`

// Remove uninstalls WinBtrfs: it's deployed only for runs that test Btrfs.
func (Btrfs) Remove(m *vm.Machine) error {
	r, err := m.Guest.PS(`if (Get-Service btrfs -ErrorAction SilentlyContinue) { cmd /c "C:\opt\winbtrfs\uninstall.bat <nul 2>&1"; "RC=$LASTEXITCODE" } else { 'NONE' }`, 10*time.Minute)
	if err != nil {
		return err
	}
	if strings.Contains(r.Stdout, "NONE") {
		return nil
	}
	if !strings.Contains(r.Stdout, "RC=0") {
		return fmt.Errorf("uninstalling WinBtrfs:\n%s", report.Tail(r.Stdout, 2000))
	}
	return m.Reboot(15 * time.Minute)
}

// DistDir is none: Deploy brings the files, and has its own installer install them.
func (Btrfs) DistDir(string) string { return "" }

// Deploy runs install.bat if the guest doesn't run the WinBtrfs built here, and restarts it.
func (Btrfs) Deploy(m *vm.Machine, repoRoot string) (string, error) {
	g := m.Guest
	dist := filepath.Join(repoRoot, "dist", "btrfs")
	if _, err := os.Stat(filepath.Join(dist, "amd64", "btrfs.sys")); err != nil {
		return "", fmt.Errorf("%w (run make build)", err)
	}
	if _, err := g.MustPS(`Add-MpPreference -ExclusionPath C:\winbtrfs,C:\opt,C:\Windows\System32\drivers\btrfs.sys -ErrorAction SilentlyContinue`, 2*time.Minute); err != nil {
		return "", err
	}
	files := func(dir string, names ...string) (paths []string) {
		for _, n := range names {
			paths = append(paths, filepath.Join(dir, n))
		}
		return
	}
	if err := g.Push(guestDir, files(dist, "btrfs.inf", "btrfs-vol.inf", "install.bat", "uninstall.bat")...); err != nil {
		return "", err
	}
	if err := g.Push(guestDir+`\amd64`, files(filepath.Join(dist, "amd64"), "btrfs.sys", "shellbtrfs.dll", "ubtrfs.dll", "mkbtrfs.exe")...); err != nil {
		return "", err
	}
	const current = `"CURRENT=" + ((Get-Service btrfs -ErrorAction SilentlyContinue).Status -eq 'Running' -and
 (Get-FileHash C:\winbtrfs\amd64\btrfs.sys).Hash -eq (Get-FileHash C:\Windows\System32\drivers\btrfs.sys -ErrorAction SilentlyContinue).Hash)`
	r, err := g.PS(current, time.Minute)
	if err != nil {
		return "", err
	}
	if strings.Contains(r.Stdout, "CURRENT=True") {
		return "WinBtrfs: driver is current\n", nil
	}
	r, err = g.PS(`cmd /c "C:\winbtrfs\install.bat --uid 1000 <nul 2>&1"; "RC=$LASTEXITCODE"`, 10*time.Minute)
	if err != nil {
		return "", err
	}
	if !strings.Contains(r.Stdout, "RC=0") {
		return "", fmt.Errorf("installing WinBtrfs:\n%s", report.Tail(r.Stdout, 2000))
	}
	if err := m.Reboot(15 * time.Minute); err != nil {
		return "", fmt.Errorf("rebooting after WinBtrfs install: %w", err)
	}
	r, err = g.PS(current, time.Minute)
	if err != nil {
		return "", err
	}
	if !strings.Contains(r.Stdout, "CURRENT=True") {
		return "", fmt.Errorf("WinBtrfs doesn't run after installing it")
	}
	return "WinBtrfs: installed, guest rebooted\n", nil
}

// volumesPS defines Btrfs-Volumes: "\\?\Volume{...}\ {fsid}" for each volume that WinBtrfs
// made a device for (those of plain, non-removable disks), and Btrfs-Fsid: the id of the file
// system at a byte offset of a disk, as in the device's name.
const volumesPS = `
Add-Type -Namespace WL -Name Dev -MemberDefinition @'
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] static extern uint QueryDosDeviceW(string name, System.Text.StringBuilder target, int max);
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] static extern Microsoft.Win32.SafeHandles.SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
public static string Target(string name) {
	var sb = new System.Text.StringBuilder(1024);
	return QueryDosDeviceW(name, sb, 1024) == 0 ? "" : sb.ToString();
}
public static byte[] Read(string name, long off, int n) {
	using (var h = CreateFileW(name, 0x80000000, 3, IntPtr.Zero, 3, 0, IntPtr.Zero)) {
		if (h.IsInvalid) throw new System.ComponentModel.Win32Exception();
		using (var f = new System.IO.FileStream(h, System.IO.FileAccess.Read)) {
			f.Position = off;
			var b = new byte[n];
			int got = 0, r;
			while (got < n && (r = f.Read(b, got, n - got)) > 0) got += r;
			return b;
		}
	}
}
'@
function Btrfs-Volumes {
    foreach ($v in @(Get-CimInstance Win32_Volume | ForEach-Object DeviceID)) {
        $t = [WL.Dev]::Target($v.Substring(4).TrimEnd('\'))
        if ($t -match '^\\Device\\Btrfs(\{[0-9a-fA-F-]+\})$') { $v + ' ' + $Matches[1].ToLower() }
    }
}
function Btrfs-Fsid([int]$disk, [long]$off) {
    $b = [WL.Dev]::Read("\\.\PhysicalDrive$disk", $off + 65536, 4096)
    if ([Text.Encoding]::ASCII.GetString($b, 64, 8) -ne '_BHRfS_M') { throw "no Btrfs on disk $disk at $off" }
    $h = ($b[32..47] | ForEach-Object { $_.ToString('x2') }) -join ''
    '{' + $h.Substring(0, 8) + '-' + $h.Substring(8, 4) + '-' + $h.Substring(12, 4) + '-' + $h.Substring(16, 4) + '-' + $h.Substring(20) + '}'
}
`

// MountOwnVolume brings the disk online and gives its volume the drive letter: the one that
// WinBtrfs made, or (removable disks) the partition's own, on which WinBtrfs mounts directly.
func (Btrfs) MountOwnVolume(g *vm.Guest, disk, part int, letter string) error {
	_, err := g.MustPS(volumesPS+fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Set-Disk -Number %[1]d -IsOffline $false -ErrorAction SilentlyContinue
$p = Get-Partition -DiskNumber %[1]d -PartitionNumber %[2]d
$id = Btrfs-Fsid %[1]d $p.Offset
$vol = $null
for ($i = 0; $i -lt 20 -and -not $vol; $i++) {
    $vol = @(Btrfs-Volumes | Where-Object { $_.EndsWith($id) } | ForEach-Object { $_.Split(' ')[0] })[0]
    if (-not $vol) { Start-Sleep 1 }
}
if ($vol) {
    foreach ($old in @((Get-CimInstance Win32_Volume | Where-Object DeviceID -eq $vol).DriveLetter)) {
        if ($old -and $old -ne '%[3]s:') { mountvol $old /D }
    }
    if ([WL.Dev]::Target('%[3]s:') -notlike '\Device\Btrfs*') { mountvol '%[3]s:' $vol }
} elseif ($p.DriveLetter -ne '%[3]s') {
    $p | Set-Partition -NewDriveLetter %[3]s
}
for ($i = 0; $i -lt 30 -and -not (Test-Path %[3]s:\); $i++) { Start-Sleep 1 }
if (-not (Test-Path %[3]s:\)) { throw "no file system at %[3]s: (volume '$vol' of $id): $(@(Btrfs-Volumes) -join ', ')" }
`, disk, part, letter), 5*time.Minute)
	return err
}

// UnmountOwnVolume locks and dismounts the volume, and takes the disk offline while holding it.
func (Btrfs) UnmountOwnVolume(g *vm.Guest, disk int, letter string) error {
	r, err := g.PS(fmt.Sprintf(`cmd /c "%s\e4test.exe offline %s %d 2>&1"; "RC=$LASTEXITCODE"`, g.ToolDir, letter, disk), 5*time.Minute)
	if err != nil {
		return err
	}
	if !strings.Contains(r.Stdout, "RC=0") || !strings.Contains(r.Stdout, "OFFLINE_OK") {
		return fmt.Errorf("dismounting %s: (disk %d) failed:\n%s", letter, disk, report.Tail(r.Stdout, 2000))
	}
	_, err = g.MustPS(fmt.Sprintf(`
for ($i = 0; $i -lt 60 -and (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }
if (Test-Path %[1]s:\) { throw '%[1]s: is still present with its disk offline' }
`, letter), 5*time.Minute)
	return err
}

// Cleanup verifies that WinBtrfs has let go of its volumes once all test disks are unplugged.
func (Btrfs) Cleanup(g *vm.Guest, expectCorruption bool) (string, []string) {
	var left string
	for i := 0; i < 10; i++ {
		r, err := g.PS(volumesPS+`"LEFT=" + (@(Btrfs-Volumes) -join ', ')`, 2*time.Minute)
		if err != nil {
			return "", []string{"listing WinBtrfs' volumes: " + err.Error()}
		}
		_, left, _ = strings.Cut(r.Stdout, "LEFT=")
		if left = strings.TrimSpace(left); left == "" {
			return "", nil
		}
		time.Sleep(3 * time.Second)
	}
	return "", []string{"WinBtrfs still has volumes after disks were unplugged: " + left}
}
