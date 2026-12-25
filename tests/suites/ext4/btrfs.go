// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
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
	return strings.ReplaceAll(strings.TrimSpace(c.MustRunPS(`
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

// btrfsInstaller is the state of E20.
type btrfsInstaller struct{ c *harness.Ctx }

func testBtrfsInstaller(c *harness.Ctx) {
	t := btrfsInstaller{c}

	t.prepare()
	t.install()

	img := t.useVolume()

	t.removableDisks(img)

	t.must(`C:\opt\bin\uninstall-winbtrfs.bat`)

	rc, out := batch(c, `C:\inst\btrfs\install.bat`, "<nul")

	c.Expect(rc != 0 && strings.Contains(out, "Restart Windows"), "E20: install.bat between uninstall.bat and the restart: exit code %d\n%s", rc, out)
	c.Must(c.VM.Reboot(), "rebooting")
	t.expect("after uninstalling", false)
}

func (t btrfsInstaller) expect(when string, installed bool) {
	yes := map[bool]string{true: " True", false: " False"}[installed]
	var want []string

	for _, l := range []string{"service", `file drivers\btrfs.sys`, "file shellbtrfs.dll", "file ubtrfs.dll", "file mkbtrfs.exe", "command", "uninstaller", "path", "package", "Root", "TrustedPublisher"} {
		want = append(want, l+yes)
	}

	want = append(want, "key False", "shell"+yes)

	expectState(t.c, "E20 "+when, btrfsState, strings.Join(want, "\n"))
}

func (t btrfsInstaller) must(path string, args ...string) {
	rc, out := batch(t.c, path, args...)

	t.c.Expect(rc == 0, "E20: %s failed with exit code %d:\n%s", path, rc, out)
}

// settings checks the uid, the gid, the permissions of new files and folders, and AllowRemovable.
func (t btrfsInstaller) settings(when, want string) {
	got := strings.TrimSpace(t.c.MustRunPS(`$p = Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\btrfs
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
'{0} {1} {2} {3} {4}' -f (Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\btrfs\Mappings).$sid, (Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\btrfs\GroupMappings).$sid, [Convert]::ToString($p.DefaultFileMode, 8), [Convert]::ToString($p.DefaultDirMode, 8), $p.AllowRemovable`, time.Minute))

	t.c.Expect(got == want, "E20 %s: uid, gid, permissions of new files and folders, and AllowRemovable are %q, expected %q", when, got, want)
}

// prepare pushes the installer, and makes the machine one that never had WinBtrfs.
func (t btrfsInstaller) prepare() {
	c := t.c

	c.Must(btrfsfs.PushInstaller(c.Guest, c.Root, `C:\inst\btrfs`), "pushing WinBtrfs")

	if strings.Contains(btrfsState(c), "service True") { // (from tests of Btrfs)
		t.must(`C:\opt\bin\uninstall-winbtrfs.bat`)
		c.Must(c.VM.Reboot(), "rebooting")
	}

	// The PATH has to go with the last tool. What the harness and WinExt4 have there is put aside meanwhile.
	c.MustRunPS(`if (Test-Path C:\opt\bin) { Rename-Item C:\opt\bin bin.e20 }
$p = [Environment]::GetEnvironmentVariable('Path', 'Machine')
[Environment]::SetEnvironmentVariable('Path', (($p -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ne 'C:\opt\bin' }) -join ';'), 'Machine')`, time.Minute)

	t.expect("before installing", false)
}

func (t btrfsInstaller) install() {
	c := t.c
	// as uninstall.bat leaves it, if nobody has logged on after the restart
	const runOnce = `HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce`

	c.MustRunPS(`if (-not (Test-Path `+runOnce+`)) { New-Item `+runOnce+` | Out-Null }; Set-ItemProperty `+runOnce+` WinBtrfs 'cmd /c rem'`, time.Minute)
	t.must(`C:\inst\btrfs\install.bat`, "<nul")
	t.settings("after install.bat and Enter", "1000 1000 644 755 0")
	c.Expect(strings.TrimSpace(c.RunPS(`(Get-Item `+runOnce+`).Property -contains 'WinBtrfs'`, time.Minute).Stdout) == "False",
		"E20: install.bat left the removal of the device for the next logon")

	t.expect("after installing", true)
	t.must(`C:\inst\btrfs\install.bat`, "--uid", "1234", "--file-mode", "0600", "--dir-mode", "711", "<nul")
	t.settings("after installing again with flags", "1234 1234 600 711 0")
	t.must(`C:\inst\btrfs\install.bat`, "<nul")
	t.settings("after installing again and Enter", "1234 1234 600 711 0")

	rc, out := batch(c, `C:\inst\btrfs\install.bat`, "--dir-mode", "rwx", "<nul")

	c.Expect(rc != 0 && strings.Contains(out, "not permissions"), "E20: install.bat --dir-mode rwx: exit code %d\n%s", rc, out)
	t.expect("after installing again", true)
	expectLocked(c, "E20 after installing", makeLockUser(c), `C:\opt\bin`, `btrfs.exe`)
	c.Expect(!strings.Contains(c.MustRunPS(`Test-Path C:\opt\bin\winbtrfs-setup`, time.Minute), "True"), "E20: install.bat left its temporary folder")
	c.Must(c.VM.Reboot(), "rebooting")
	c.Expect(strings.TrimSpace(c.MustRunPS(`(Get-Service btrfs).Status`, time.Minute)) == "Running", "E20: WinBtrfs doesn't run")
}

// useVolume makes a volume with mkbtrfs.exe, checks whose its new files are, and returns the disk's image.
func (t btrfsInstaller) useVolume() (img string) {
	c := t.c
	img = c.Path("e20.img")

	c.Must(image.CreateSparse(img, 512<<20), "creating the disk")

	n := c.Attach("e20", img, harness.DiskOpts{NVMe: true})
	out := c.MustRunPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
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

	c.MustRunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", n), time.Minute)
	c.Detach("e20")

	return img
}

// removableDisks: a volume on a USB disk is mounted only if that was chosen when installing.
func (t btrfsInstaller) removableDisks(img string) {
	c := t.c

	c.Attach("e20u", img, harness.DiskOpts{})
	c.Expect(!volumeOf(c, "Btrfs"), "E20: Btrfs on a USB disk is mounted, though removable disks are to be left alone")
	c.Detach("e20u")

	// in a container it's WinLUKS that decides, also on an internal disk
	plain := c.Path("e20c_fs.img")

	c.Must(btrfsfs.Btrfs{}.Mkfs(plain, 128<<20, "E20C", 512, nil), "making a file system")

	ct := c.CreateContainerWith("e20c", luks.Default(), 128<<20, plain, harness.Passphrase)

	c.Open(fmt.Sprintf("disk%d", c.Attach("e20c", ct.Path, harness.DiskOpts{NVMe: true})), harness.Passphrase, "")
	c.Expect(volumeOf(c, "Btrfs"), "E20: Btrfs in a container on an internal disk isn't mounted")
	c.Close("--all")
	c.Detach("e20c")

	t.must(`C:\inst\btrfs\install.bat`, "--allow-removable", "<nul")
	t.settings("after installing again with --allow-removable", "1234 1234 600 711 1")
	c.Must(c.VM.Reboot(), "rebooting")
	c.Attach("e20u", img, harness.DiskOpts{})
	c.Expect(volumeOf(c, "Btrfs"), "E20: Btrfs on a USB disk isn't mounted, though removable disks are allowed")
	c.EjectIdle("e20u")
	c.Detach("e20u")
}
