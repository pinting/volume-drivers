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
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
)

// Compile-time checks.
var (
	_ fs.Driver   = Btrfs{}
	_ fs.OnDemand = Btrfs{}
)

// guestDir is where the installer is put in the guest (it installs to C:\opt\bin).
const guestDir = `C:\winbtrfs`

// Uninstall is the command that removes an installed WinBtrfs.
const Uninstall = `cmd /c "C:\opt\bin\uninstall-winbtrfs.bat <nul 2>&1"`

// Command is the command line tool of WinBtrfs, as installed.
const Command = `C:\opt\bin\btrfs.exe`

// Remove uninstalls WinBtrfs: it's deployed only for runs that test Btrfs.
func (Btrfs) Remove(m *vm.Machine) error {
	rc, out, err := m.Guest.Run(`if (Get-Service btrfs -ErrorAction SilentlyContinue) { `+Uninstall+` } else { 'NONE' }`, 10*time.Minute)
	if err != nil {
		return err
	}
	if strings.Contains(out, "NONE") {
		return nil
	}
	if rc != 0 {
		return fmt.Errorf("uninstalling WinBtrfs (%d):\n%s", rc, report.Tail(out, 2000))
	}
	return m.Reboot(15 * time.Minute)
}

// DistDir is none: Deploy brings the files, and has its own installer install them.
func (Btrfs) DistDir(string) string { return "" }

// PushInstaller copies the WinBtrfs built here, with its install.bat, to a guest directory.
func PushInstaller(g *vm.Guest, repoRoot, dir string) error {
	var paths []string
	for _, n := range []string{"btrfs.inf", "btrfs-vol.inf", "install.bat", "uninstall.bat", "btrfs.sys", "shellbtrfs.dll", "ubtrfs.dll", "mkbtrfs.exe", "btrfs.exe"} {
		paths = append(paths, filepath.Join(repoRoot, "dist", "btrfs", n))
	}
	return g.Push(dir, paths...)
}

// Deploy runs install.bat if the guest doesn't run the WinBtrfs built here, and restarts it.
func (Btrfs) Deploy(m *vm.Machine, repoRoot string) (string, error) {
	g := m.Guest
	if _, err := os.Stat(filepath.Join(repoRoot, "dist", "btrfs", "btrfs.sys")); err != nil {
		return "", fmt.Errorf("%w (run make build)", err)
	}
	if _, err := g.MustPS(`Add-MpPreference -ExclusionPath C:\winbtrfs,C:\opt,C:\Windows\System32\drivers\btrfs.sys -ErrorAction SilentlyContinue`, 2*time.Minute); err != nil {
		return "", err
	}
	if err := PushInstaller(g, repoRoot, guestDir); err != nil {
		return "", err
	}
	const current = `"CURRENT=" + ((Get-Service btrfs -ErrorAction SilentlyContinue).Status -eq 'Running' -and -not (@{
	'btrfs.sys' = 'C:\Windows\System32\drivers'; 'shellbtrfs.dll' = 'C:\Windows\System32'; 'btrfs.exe' = 'C:\opt\bin' }.GetEnumerator() |
 Where-Object { (Get-FileHash "C:\winbtrfs\$($_.Key)").Hash -ne (Get-FileHash "$($_.Value)\$($_.Key)" -ErrorAction SilentlyContinue).Hash }))`
	isCurrent := func() bool { return strings.Contains(g.Out(current, time.Minute), "CURRENT=True") }
	if isCurrent() {
		return "WinBtrfs: driver is current\n", nil
	}
	rc, out, err := g.Run(`cmd /c "C:\winbtrfs\install.bat --uid 1000 --allow-removable <nul 2>&1"`, 10*time.Minute)
	if err != nil {
		return "", err
	}
	if rc != 0 {
		return "", fmt.Errorf("installing WinBtrfs (%d):\n%s", rc, report.Tail(out, 2000))
	}
	if err := m.Reboot(15 * time.Minute); err != nil {
		return "", fmt.Errorf("rebooting after WinBtrfs install: %w", err)
	}
	if !isCurrent() {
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
# (Test-Path throws if the volume refuses to be opened, as it does for a moment while it's dismounted)
$there = $false; $why = ''
for ($i = 0; $i -lt 30 -and -not $there; $i++) {
    if ($i) { Start-Sleep 1 }
    try { $there = Test-Path %[3]s:\ } catch { $why = "$_" }
}
if (-not $there) { throw "no file system at %[3]s: (volume '$vol' of $id; $why): $(@(Btrfs-Volumes) -join ', ')" }
`, disk, part, letter), 5*time.Minute)
	return err
}

// UnmountOwnVolume locks and dismounts the volume, and takes the disk offline while holding it.
func (Btrfs) UnmountOwnVolume(g *vm.Guest, disk int, letter string) error {
	return fs.TakeOffline(g, disk, letter)
}

// Cleanup verifies that WinBtrfs has let go of its volumes once all test disks are unplugged.
func (Btrfs) Cleanup(g *vm.Guest, expectCorruption bool) (string, []string) {
	var left string
	var err error
	wait.Until(30*time.Second, 3*time.Second, func() bool {
		var r vm.PSResult
		if r, err = g.PS(volumesPS+`"LEFT=" + (@(Btrfs-Volumes) -join ', ')`, 2*time.Minute); err != nil {
			return true
		}
		_, left, _ = strings.Cut(r.Stdout, "LEFT=")
		left = strings.TrimSpace(left)
		return left == ""
	})
	switch {
	case err != nil:
		return "", []string{"listing WinBtrfs' volumes: " + err.Error()}
	case left != "":
		return "", []string{"WinBtrfs still has volumes after disks were unplugged: " + left}
	}
	return "", nil
}
