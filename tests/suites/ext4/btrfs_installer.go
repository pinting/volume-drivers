// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	_ "embed"
	"fmt"
	"slices"
	"strconv"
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

const (
	btrfsInstall   = `C:\inst\btrfs\install.bat`
	btrfsUninstall = `C:\opt\bin\uninstall-winbtrfs.bat`
)

// btrfsStateScript prints everything that the installer leaves behind, with one line per item.
const btrfsStateScript = `
'service ' + [bool](Get-Service btrfs -ErrorAction SilentlyContinue)
foreach ($f in 'drivers\btrfs.sys','shellbtrfs.dll','ubtrfs.dll','mkbtrfs.exe') { "file $f " + (Test-Path "$env:SystemRoot\System32\$f") }
'command ' + (Test-Path C:\opt\bin\btrfs.exe)
'uninstaller ' + (Test-Path C:\opt\bin\uninstall-winbtrfs.bat)
'path ' + (([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';') -contains 'C:\opt\bin')
'package ' + [bool](Select-String -Quiet -SimpleMatch -Path "$env:SystemRoot\INF\oem*.inf" 'ROOT\btrfs')
foreach ($s in 'Root','TrustedPublisher') { "$s " + [bool](Get-ChildItem "Cert:\LocalMachine\$s" | Where-Object Subject -like 'CN=WinBtrfs on *') }
'key ' + [bool](Get-ChildItem Cert:\LocalMachine\My | Where-Object Subject -like 'CN=WinBtrfs on *')
'shell ' + (Test-Path 'Registry::HKEY_CLASSES_ROOT\CLSID\{2690B74F-F353-422D-BB12-401581EEF8F1}')
`

// btrfsSettingsScript prints the uid, the gid, the permissions of new files and directories, and
// AllowRemovable.
const btrfsSettingsScript = `
$key = 'HKLM:\SYSTEM\CurrentControlSet\Services\btrfs'
$p = Get-ItemProperty $key
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$uid = (Get-ItemProperty "$key\Mappings").$sid
$gid = (Get-ItemProperty "$key\GroupMappings").$sid
'{0} {1} {2} {3} {4}' -f $uid, $gid, [Convert]::ToString($p.DefaultFileMode, 8), [Convert]::ToString($p.DefaultDirMode, 8), $p.AllowRemovable`

//go:embed btrfs_volume.ps1
var btrfsVolumeScript string

func testBtrfsInstaller(c *harness.Ctx) {
	prepareWithoutBtrfs(c)
	installBtrfs(c)
	checkBtrfsInUse(c)

	disk := useBtrfsVolume(c)

	checkBtrfsRemovable(c, disk)
	mustRunInstaller(c, btrfsUninstall)
	checkInstallerRefuses(c, "Restart Windows", btrfsInstall, "<nul")
	c.Must(c.VM.Reboot(), "rebooting")
	checkBtrfsMachine(c, "after uninstalling", false)
}

func checkBtrfsMachine(c *harness.Ctx, when string, installed bool) {
	is := map[bool]string{true: " True", false: " False"}[installed]

	var want []string

	for _, item := range []string{
		"service", `file drivers\btrfs.sys`, "file shellbtrfs.dll", "file ubtrfs.dll", "file mkbtrfs.exe",
		"command", "uninstaller", "path", "package", "Root", "TrustedPublisher",
	} {
		want = append(want, item+is)
	}

	checkMachine(c, when, btrfsStateScript, append(want, "key False", "shell"+is))
}

func checkBtrfsSettings(c *harness.Ctx, when, want string) {
	got := strings.TrimSpace(c.MustRunPS(btrfsSettingsScript, time.Minute))

	c.Expect(got == want,
		"E20 %s: uid, gid, permissions of new files and folders, and AllowRemovable are %q, expected %q", when, got, want)
}

// prepareWithoutBtrfs copies the installer to the guest, and removes everything that might be left
// of WinBtrfs.
func prepareWithoutBtrfs(c *harness.Ctx) {
	c.Must(btrfsfs.PushInstaller(c.Guest, c.Root, `C:\inst\btrfs`), "pushing WinBtrfs")

	if strings.Contains(c.MustRunPS(btrfsStateScript, 2*time.Minute), "service True") { // left over from the Btrfs tests
		mustRunInstaller(c, btrfsUninstall)
		c.Must(c.VM.Reboot(), "rebooting")
	}

	// The PATH entry should be removed along with the last tool. So move away the ones from the
	// harness and WinExt4 while testing this.
	c.MustRunPS(`if (Test-Path C:\opt\bin) { Rename-Item C:\opt\bin bin.e20 }
$p = [Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ne 'C:\opt\bin' }
[Environment]::SetEnvironmentVariable('Path', ($p -join ';'), 'Machine')`, time.Minute)

	checkBtrfsMachine(c, "before installing", false)
}

func installBtrfs(c *harness.Ctx) {
	const runOnce = `HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce`

	// this is the state after uninstall.bat if nobody has logged on since the restart
	c.MustRunPS(`if (-not (Test-Path `+runOnce+`)) { New-Item `+runOnce+` | Out-Null }
Set-ItemProperty `+runOnce+` WinBtrfs 'cmd /c rem'`, time.Minute)

	mustRunInstaller(c, btrfsInstall, "<nul")
	checkBtrfsSettings(c, "after install.bat and Enter", "1000 1000 644 755 0")

	left := c.MustRunPS(`(Get-Item `+runOnce+`).Property -contains 'WinBtrfs'`, time.Minute)

	c.Expect(strings.TrimSpace(left) == "False", "E20: install.bat left the removal of the device for the next logon")
	checkBtrfsMachine(c, "after installing", true)
	mustRunInstaller(c, btrfsInstall, "--uid", "1234", "--file-mode", "0600", "--dir-mode", "711", "<nul")
	checkBtrfsSettings(c, "after installing again with flags", "1234 1234 600 711 0")
	mustRunInstaller(c, btrfsInstall, "<nul")
	checkBtrfsSettings(c, "after installing again and Enter", "1234 1234 600 711 0")
	checkInstallerRefuses(c, "not permissions", btrfsInstall, "--dir-mode", "rwx", "<nul")
	checkBtrfsMachine(c, "after installing again", true)
}

func checkBtrfsInUse(c *harness.Ctx) {
	checkLocked(c, "after installing", createLockUser(c), `C:\opt\bin`, `btrfs.exe`)

	left := strings.TrimSpace(c.MustRunPS(`Test-Path C:\opt\bin\winbtrfs-setup`, time.Minute))

	c.Expect(left == "False", "E20: install.bat left its temporary folder")
	c.Must(c.VM.Reboot(), "rebooting")

	status := strings.TrimSpace(c.MustRunPS(`(Get-Service btrfs).Status`, time.Minute))

	c.Expect(status == "Running", "E20: WinBtrfs doesn't run: %s", status)
}

// useBtrfsVolume creates a volume using mkbtrfs.exe, checks the owner of new files on it, and
// returns the image of the disk.
func useBtrfsVolume(c *harness.Ctx) string {
	img := c.Path("e20.img")

	c.Must(image.CreateSparse(img, 512<<20), "creating the disk")

	disk := strconv.Itoa(c.Attach("e20", img, harness.DiskOpts{NVMe: true}))
	out := c.MustRunPS(harness.RenderPS(btrfsVolumeScript, map[string]string{"disk": disk}), 5*time.Minute)
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(out), "\r", ""), "\n")

	c.Expect(slices.Contains(lines, "file 1234 1234 600") && slices.Contains(lines, "dir 1234 1234 711"),
		"E20: owner and mode of new files after install.bat --uid 1234 --file-mode 0600 --dir-mode 711:\n%s", out)

	c.MustRunPS("Set-Disk -Number "+disk+" -IsOffline $true", time.Minute)
	c.Detach("e20")

	return img
}

// checkBtrfsRemovable checks that a volume on a USB disk is only mounted if this was enabled when
// installing.
func checkBtrfsRemovable(c *harness.Ctx, img string) {
	c.Attach("e20u", img, harness.DiskOpts{})
	c.Expect(!hasFileSystem(c, "Btrfs"),
		"E20: Btrfs on a USB disk is mounted, though removable disks are to be left alone")

	c.Detach("e20u")
	checkBtrfsContainer(c)
	mustRunInstaller(c, btrfsInstall, "--allow-removable", "<nul")
	checkBtrfsSettings(c, "after installing again with --allow-removable", "1234 1234 600 711 1")
	c.Must(c.VM.Reboot(), "rebooting")
	c.Attach("e20u", img, harness.DiskOpts{})
	c.Expect(hasFileSystem(c, "Btrfs"), "E20: Btrfs on a USB disk isn't mounted, though removable disks are allowed")
	c.EjectIdle("e20u")
	c.Detach("e20u")
}

// checkBtrfsContainer checks that for a volume in a container this is up to WinLUKS, including on
// an internal disk.
func checkBtrfsContainer(c *harness.Ctx) {
	plain := c.Path("e20c_fs.img")

	c.Must(btrfsfs.Btrfs{}.Mkfs(plain, 128<<20, "E20C", 512, nil), "making a file system")

	container := c.CreateContainerWith("e20c", luks.Default(), 128<<20, plain, harness.Passphrase)
	disk := c.Attach("e20c", container.Path, harness.DiskOpts{NVMe: true})

	c.Open(fmt.Sprintf("disk%d", disk), harness.Passphrase, "")
	c.Expect(hasFileSystem(c, "Btrfs"), "E20: Btrfs in a container on an internal disk isn't mounted")
	c.Close("--all")
	c.Detach("e20c")
}
