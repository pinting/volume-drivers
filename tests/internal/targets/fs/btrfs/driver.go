// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
)

// Compile-time check that Btrfs implements fs.Driver.
var _ fs.Driver = Btrfs{}

// UninstallCommand is the command for uninstalling WinBtrfs.
const UninstallCommand = `cmd /c "C:\opt\volume-drivers\winbtrfs\uninstall.bat <nul 2>&1"`

// ToolPath is the installed command line tool of WinBtrfs.
const ToolPath = `C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe`

var installerFiles = []string{
	"btrfs.inf", "btrfs-vol.inf", "install.bat", "uninstall.bat",
	"btrfs.sys", "shellbtrfs.dll", "ubtrfs.dll", "mkbtrfs.exe", "btrfs.exe",
}

// PushInstaller copies our build of WinBtrfs and its install.bat to a directory in the guest.
func PushInstaller(g *vm.Guest, repoRoot, dir string) error {
	var paths []string

	for _, name := range installerFiles {
		paths = append(paths, filepath.Join(repoRoot, "dist", "btrfs", name))
	}

	return g.Push(dir, paths...)
}

// CheckInstalled checks that the driver is running.
func (Btrfs) CheckInstalled(g *vm.Guest) error {
	status := strings.TrimSpace(g.ReadOutput(`(Get-Service btrfs).Status`, time.Minute))

	if status != "Running" {
		return fmt.Errorf("WinBtrfs doesn't run: %q", status)
	}

	// only log errors; the driver notices changes to its key
	_, err := g.MustRunPS(`Set-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\btrfs -Name DebugLogLevel -Value 1 -Type DWord; Start-Sleep 1`, time.Minute)

	return err
}

// readLog returns WinBtrfs' log. The driver keeps the file open.
func readLog(g *vm.Guest) string {
	r, err := g.RunPS(`if (Test-Path C:\btrfs.log) {
    $f = [IO.File]::Open('C:\btrfs.log', 'Open', 'Read', 'ReadWrite')
    if ($f.Length -gt 200KB) { [void]$f.Seek(-200KB, 'End') }
    (New-Object IO.StreamReader $f).ReadToEnd()
}`, time.Minute)

	if err != nil {
		return "(couldn't read WinBtrfs' log: " + err.Error() + ")"
	}

	return r.Stdout
}

// volumeFunctions defines two functions. Btrfs-Volumes returns "\\?\Volume{...}\ {fsid}" for each
// volume for which WinBtrfs has created a device, i.e. those on normal non-removable disks.
// Btrfs-Fsid returns the ID of the filesystem at an offset on a disk, in the same form as in the
// device's name.
const volumeFunctions = `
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

// mountScript assigns a drive letter to the volume of a partition (disk, partition), and waits for
// its filesystem.
const mountScript = `
$ErrorActionPreference = 'Stop'
Set-Disk -Number %[1]d -IsOffline $false -ErrorAction SilentlyContinue
$p = Get-Partition -DiskNumber %[1]d -PartitionNumber %[2]d
$id = Btrfs-Fsid %[1]d $p.Offset
$vol = $null
for ($i = 0; $i -lt 100 -and -not $vol; $i++) {
    $vol = @(Btrfs-Volumes | Where-Object { $_.EndsWith($id) } | ForEach-Object { $_.Split(' ')[0] })[0]
    if (-not $vol) { Start-Sleep -Milliseconds 200 }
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
for ($i = 0; $i -lt 150 -and -not $there; $i++) {
    if ($i) { Start-Sleep -Milliseconds 200 }
    try { $there = Test-Path %[3]s:\ } catch { $why = "$_" }
}
if (-not $there) { throw "no file system at %[3]s: (volume '$vol' of $id; $why): $(@(Btrfs-Volumes) -join ', ')" }
`

// MountOwnVolume brings the disk online and assigns the drive letter to its volume. This is either
// the one created by WinBtrfs or, for removable disks, the partition's own, on which WinBtrfs is
// mounted directly.
func (Btrfs) MountOwnVolume(g *vm.Guest, disk, part int, letter string) error {
	_, err := g.MustRunPS(volumeFunctions+fmt.Sprintf(mountScript, disk, part, letter), 5*time.Minute)

	return err
}

// UnmountOwnVolume locks and dismounts the volume, and takes the disk offline while still holding
// the lock.
func (Btrfs) UnmountOwnVolume(g *vm.Guest, disk int, letter string) error {
	return fs.TakeOffline(g, disk, letter)
}

// Cleanup checks that WinBtrfs has released its volumes after all test disks have been unplugged.
func (Btrfs) Cleanup(g *vm.Guest, expectCorruption bool) (string, []string) {
	log := "--- winbtrfs ---\n" + readLog(g)

	var left string
	var err error

	wait.Until(30*time.Second, time.Second, func() bool {
		left, err = listVolumes(g)

		return err != nil || left == ""
	})

	if err != nil {
		return log, []string{"listing WinBtrfs' volumes: " + err.Error()}
	}

	if left != "" {
		return log, []string{"WinBtrfs still has volumes after disks were unplugged: " + left}
	}

	return log, nil
}

func listVolumes(g *vm.Guest) (string, error) {
	r, err := g.RunPS(volumeFunctions+`"LEFT=" + (@(Btrfs-Volumes) -join ', ')`, 2*time.Minute)

	if err != nil {
		return "", err
	}

	_, volumes, ok := strings.Cut(r.Stdout, "LEFT=")

	if !ok {
		return "", fmt.Errorf("%s", r.Stderr)
	}

	return strings.TrimSpace(volumes), nil
}
