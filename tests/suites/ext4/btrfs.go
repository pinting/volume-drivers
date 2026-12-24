// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:      "E20",
		Name:    "btrfs-installer",
		Run:     testBtrfsInstaller,
		Reboots: true,
		Title:   "install.bat and uninstall.bat of WinBtrfs: it loads, formats and uses a volume, whose files have the Linux user and permissions it was told, leaves removable disks alone unless told otherwise, and leaves nothing behind",
	})
}

// btrfsState is what the installer leaves on the machine, one line per item.
func btrfsState(c *harness.Ctx) string {
	return strings.ReplaceAll(strings.TrimSpace(c.MustPS(`
'service ' + [bool](Get-Service btrfs -ErrorAction SilentlyContinue)
foreach ($f in 'drivers\btrfs.sys','shellbtrfs.dll','ubtrfs.dll','mkbtrfs.exe') { "file $f " + (Test-Path "$env:SystemRoot\System32\$f") }
'command ' + (Test-Path C:\opt\bin\btrfs.exe)
'uninstaller ' + (Test-Path C:\opt\bin\uninstall-winbtrfs.bat)
'path ' + (([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';') -contains 'C:\opt\bin')
'package ' + [bool](Select-String -Quiet -SimpleMatch -Path "$env:SystemRoot\INF\oem*.inf" 'ROOT\btrfs')
foreach ($s in 'Root','TrustedPublisher') { "$s " + [bool](Get-ChildItem "Cert:\LocalMachine\$s" | Where-Object Subject -like 'CN=WinBtrfs on *') }
'key ' + [bool](Get-ChildItem Cert:\LocalMachine\My | Where-Object Subject -like 'CN=WinBtrfs on *')
'shell ' + (Test-Path 'Registry::HKEY_CLASSES_ROOT\CLSID\{2690B74F-F353-422D-BB12-401581EEF8F1}')
`, 2*time.Minute)), "\r", "")
}

func testBtrfsInstaller(c *harness.Ctx) {
	dumps := c.Bugchecks()
	expect := func(when string, installed bool) {
		yes := map[bool]string{true: " True", false: " False"}[installed]
		var want []string
		for _, l := range []string{"service", `file drivers\btrfs.sys`, "file shellbtrfs.dll", "file ubtrfs.dll", "file mkbtrfs.exe", "command", "uninstaller", "path", "package", "Root", "TrustedPublisher"} {
			want = append(want, l+yes)
		}
		want = append(want, "key False", "shell"+yes)
		expectState(c, "E20 "+when, btrfsState, strings.Join(want, "\n"))
	}
	must := func(path string, args ...string) {
		rc, out := batch(c, path, args...)
		c.Expect(rc == 0, "E20: %s failed with exit code %d:\n%s", path, rc, out)
	}
	reboot := func() { c.Must(c.VM.Reboot(15*time.Minute), "rebooting") }
	installed := false
	c.Defer(func() {
		if installed {
			batch(c, `C:\inst\btrfs\uninstall.bat`)
			reboot()
		}
		c.PS(`Remove-Item -Recurse -Force C:\inst -ErrorAction SilentlyContinue`, time.Minute)
	})

	c.MustPS(`Add-MpPreference -ExclusionPath C:\inst,C:\opt -ErrorAction SilentlyContinue`, 2*time.Minute)
	c.Must(btrfsfs.PushInstaller(c.G, c.Root, `C:\inst\btrfs`), "pushing WinBtrfs")
	if strings.Contains(btrfsState(c), "service True") { // (from tests of Btrfs)
		must(`C:\opt\bin\uninstall-winbtrfs.bat`)
		reboot()
	}
	// The PATH has to go with the last tool. What the harness and WinExt4 have there is put aside meanwhile.
	c.MustPS(`if (Test-Path C:\opt\bin) { Rename-Item C:\opt\bin bin.e20 }
$p = [Environment]::GetEnvironmentVariable('Path', 'Machine'); Set-Content C:\inst\path.txt $p
[Environment]::SetEnvironmentVariable('Path', (($p -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ne 'C:\opt\bin' }) -join ';'), 'Machine')`, time.Minute)
	c.Defer(func() {
		c.PS(`if (Test-Path C:\opt\bin.e20) {
    foreach ($f in @(Get-ChildItem C:\opt\bin -ErrorAction SilentlyContinue)) { Move-Item $f.FullName C:\opt\bin.e20 -Force }
    if (Test-Path C:\opt\bin) { [IO.Directory]::Delete('C:\opt\bin') }
    Rename-Item C:\opt\bin.e20 bin
    [Environment]::SetEnvironmentVariable('Path', (Get-Content C:\inst\path.txt), 'Machine')
}`, 2*time.Minute)
	})
	expect("before installing", false)

	// as uninstall.bat leaves it, if nobody has logged on after the restart
	const runOnce = `HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce`
	c.MustPS(`if (-not (Test-Path `+runOnce+`)) { New-Item `+runOnce+` | Out-Null }; Set-ItemProperty `+runOnce+` WinBtrfs 'cmd /c rem'`, time.Minute)
	installed = true
	settings := func(when, want string) {
		got := strings.TrimSpace(c.MustPS(`$p = Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\btrfs
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
'{0} {1} {2} {3} {4}' -f (Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\btrfs\Mappings).$sid, (Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\btrfs\GroupMappings).$sid, [Convert]::ToString($p.DefaultFileMode, 8), [Convert]::ToString($p.DefaultDirMode, 8), $p.AllowRemovable`, time.Minute))
		c.Expect(got == want, "E20 %s: uid, gid, permissions of new files and folders, and AllowRemovable are %q, expected %q", when, got, want)
	}
	must(`C:\inst\btrfs\install.bat`, "<nul")
	settings("after install.bat and Enter", "1000 1000 644 755 0")
	c.Expect(strings.TrimSpace(c.PS(`(Get-Item `+runOnce+`).Property -contains 'WinBtrfs'`, time.Minute).Stdout) == "False",
		"E20: install.bat left the removal of the device for the next logon")
	expect("after installing", true)
	must(`C:\inst\btrfs\install.bat`, "--uid", "1234", "--file-mode", "0600", "--dir-mode", "711", "<nul")
	settings("after installing again with flags", "1234 1234 600 711 0")
	must(`C:\inst\btrfs\install.bat`, "<nul")
	settings("after installing again and Enter", "1234 1234 600 711 0")
	rc, out := batch(c, `C:\inst\btrfs\install.bat`, "--dir-mode", "rwx", "<nul")
	c.Expect(rc != 0 && strings.Contains(out, "not permissions"), "E20: install.bat --dir-mode rwx: exit code %d\n%s", rc, out)
	expect("after installing again", true)
	expectLocked(c, "E20 after installing", makeLockUser(c), `C:\opt\bin`, `btrfs.exe`)
	c.Expect(!strings.Contains(c.MustPS(`Test-Path C:\opt\bin\winbtrfs-setup`, time.Minute), "True"), "E20: install.bat left its temporary folder")
	reboot()
	c.Expect(strings.TrimSpace(c.MustPS(`(Get-Service btrfs).Status`, time.Minute)) == "Running", "E20: WinBtrfs doesn't run")

	img := c.Path("e20.img")
	c.Must(image.Sparse(img, 512<<20), "creating the disk")
	n := c.Attach("e20", img, harness.DiskOpts{NVMe: true})
	out = c.MustPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Initialize-Disk %[1]d -PartitionStyle GPT
$p = New-Partition -DiskNumber %[1]d -UseMaximumSize -AssignDriveLetter
$l = $p.DriveLetter
mkbtrfs.exe "${l}:" e20
if ((Get-Command btrfs.exe).Source -ne 'C:\opt\bin\btrfs.exe') { throw 'btrfs is not in the PATH' }
if ($LASTEXITCODE) { throw "mkbtrfs: $LASTEXITCODE" }
for ($i = 0; $i -lt 30; $i++) { $d = [IO.DriveInfo]::GetDrives() | Where-Object { $_.IsReady -and $_.DriveFormat -eq 'Btrfs' }; if ($d) { break }; Start-Sleep 1 }
if (-not $d) { throw 'no Btrfs volume' }
$root = $d[0].Name
[IO.File]::WriteAllText("${root}file.txt", 'written by WinBtrfs')
New-Item -ItemType Directory "${root}dir" | Out-Null
Add-Type -Namespace E20 -Name Lx -MemberDefinition @'
[DllImport("ntdll.dll")] static extern int NtQueryInformationFile(Microsoft.Win32.SafeHandles.SafeFileHandle h, long[] iosb, uint[] info, int length, int c);
[DllImport("kernel32.dll", CharSet = CharSet.Unicode)] static extern Microsoft.Win32.SafeHandles.SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
public static string Owner(string name) {
	var info = new uint[24];
	using (var h = CreateFileW(name, 0x88, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
		int status = NtQueryInformationFile(h, new long[2], info, 96, 70); // FileStatLxInformation
		return status != 0 ? status.ToString("x") : String.Format("{0} {1} {2}", info[19], info[20], Convert.ToString(info[21] & 4095, 8));
	}
}
'@
"file " + [E20.Lx]::Owner("${root}file.txt")
"dir " + [E20.Lx]::Owner("${root}dir")
`, n), 5*time.Minute)
	got := strings.Split(strings.ReplaceAll(strings.TrimSpace(out), "\r", ""), "\n")
	c.Expect(len(got) > 1 && got[len(got)-2] == "file 1234 1234 600" && got[len(got)-1] == "dir 1234 1234 711",
		"E20: owner and mode of new files after install.bat --uid 1234 --file-mode 0600 --dir-mode 711:\n%s", out)

	c.MustPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", n), time.Minute)
	c.Detach("e20")

	// the same volume on a USB disk: as chosen when installing
	mounted := func() bool {
		return wait.Until(20*time.Second, time.Second, func() bool {
			return strings.Contains(c.PS(`[IO.DriveInfo]::GetDrives() | Where-Object IsReady | ForEach-Object DriveFormat`, time.Minute).Stdout, "Btrfs")
		})
	}
	c.Attach("e20u", img, harness.DiskOpts{})
	c.Expect(!mounted(), "E20: Btrfs on a USB disk is mounted, though removable disks are to be left alone")
	c.Detach("e20u")

	// in a container it's WinLUKS that decides, also on an internal disk
	plain := c.Path("e20c_fs.img")
	c.Must(btrfsfs.Btrfs{}.Mkfs(plain, 128<<20, "E20C", 512, nil), "making a file system")
	ct := c.ContainerWith("e20c", luks.Default(), 128<<20, plain, harness.Passphrase)
	c.Open(fmt.Sprintf("disk%d", c.Attach("e20c", ct.Path, harness.DiskOpts{NVMe: true})), harness.Passphrase, "")
	c.Expect(mounted(), "E20: Btrfs in a container on an internal disk isn't mounted")
	c.Close("--all")
	c.Detach("e20c")

	must(`C:\inst\btrfs\install.bat`, "--allow-removable", "<nul")
	settings("after installing again with --allow-removable", "1234 1234 600 711 1")
	reboot()
	c.Attach("e20u", img, harness.DiskOpts{})
	c.Expect(mounted(), "E20: Btrfs on a USB disk isn't mounted, though removable disks are allowed")
	c.EjectIdle("e20u")
	c.Detach("e20u")

	must(`C:\opt\bin\uninstall-winbtrfs.bat`)
	rc, out = batch(c, `C:\inst\btrfs\install.bat`, "<nul")
	c.Expect(rc != 0 && strings.Contains(out, "Restart Windows"), "E20: install.bat between uninstall.bat and the restart: exit code %d\n%s", rc, out)
	reboot()
	expect("after uninstalling", false)
	installed = false
	c.ExpectNoNewBugchecks(dumps)
}
