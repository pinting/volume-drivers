// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:      "E26",
		Name:    "uninstall-all",
		Run:     testUninstallAll,
		Reboots: true,
		Title:   "uninstall.bat removes all three drivers and test signing, but nothing while a container is open, and also if one of them was uninstalled before; installing them again replaces an older installation in C:\\opt\\bin",
	})
}

const (
	allInstall   = `C:\install\install.bat`
	allUninstall = `C:\install\uninstall.bat`
	// the copy made by install.bat, for those who have deleted the folder
	installedUninstall = `C:\opt\volume-drivers\uninstall.bat`
)

// driverStateScript prints which of the drivers are installed.
const driverStateScript = `foreach ($s in 'winluks','winext4','btrfs') { "$s " + [bool](Get-Service $s -ErrorAction SilentlyContinue) }`

// oldInstallationScript puts the files where versions before the current ones had them, and also a program
// of someone else into the PATH.
const oldInstallationScript = `$ErrorActionPreference = 'Stop'
[void](New-Item -ItemType Directory -Force C:\opt\bin)
Copy-Item C:\install\luks\winluks.exe, C:\install\luks\winlukstray.exe, C:\install\ext4\winext4.sys, C:\install\ext4\winext4.inf,
    C:\install\ext4\mkext4.exe, C:\install\btrfs\btrfs.exe C:\opt\bin
foreach ($n in 'winluks','winext4','winbtrfs','volume-drivers') { Copy-Item C:\install\uninstall.bat "C:\opt\bin\uninstall-$n.bat" }
Copy-Item C:\install\btrfs\mkbtrfs.exe C:\Windows\System32
$key = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey('SYSTEM\CurrentControlSet\Control\Session Manager\Environment', $true)
$path = $key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
$key.SetValue('Path', "$path;C:\opt\bin;%SystemRoot%\e26", 'ExpandString')`

// checkOldReplaced checks that nothing is left of the old files and their entry in the PATH, and that the
// entries of others haven't changed.
func checkOldReplaced(c *harness.Ctx) {
	out := strings.TrimSpace(c.MustRunPS(`$key = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey('SYSTEM\CurrentControlSet\Control\Session Manager\Environment', $true)
$path = $key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
$parts = $path -split ';'
'{0} {1} {2} {3} {4}' -f (Test-Path C:\opt\bin), (Test-Path C:\Windows\System32\mkbtrfs.exe), ($parts -contains 'C:\opt\bin'), ($parts -contains '%SystemRoot%\e26'), $key.GetValueKind('Path')
$key.SetValue('Path', (($parts | Where-Object { $_ -ne '%SystemRoot%\e26' }) -join ';'), 'ExpandString')`, time.Minute))

	c.Expect(out == "False False False True ExpandString",
		"E26: after installing over an old installation: C:\\opt\\bin, mkbtrfs.exe in System32, the old entry in the PATH, someone else's entry, its type: %s", out)

	files := strings.ReplaceAll(strings.TrimSpace(c.MustRunPS(`Get-ChildItem -Force C:\opt, C:\opt\volume-drivers | ForEach-Object FullName`, time.Minute)), "\r", "")

	c.Expect(files == strings.Join([]string{
		`C:\opt\volume-drivers`, `C:\opt\volume-drivers\winbtrfs`, `C:\opt\volume-drivers\winext4`,
		`C:\opt\volume-drivers\winluks`, `C:\opt\volume-drivers\uninstall.bat`,
	}, "\n"), "E26: C:\\opt has\n%s", files)
}

func testUninstallAll(c *harness.Ctx) {
	container := c.CreateContainerWith("e26", luks.Default(), 16<<20, "", installPassphrase)
	disk := c.Attach("e26", container.Path, harness.DiskOpts{})

	rc, out := runInstalledWinluks(c, installPassphrase, fmt.Sprintf("open disk%d --no-letter", disk))

	c.Expect(rc == 0, "E26: opening the container:\n%s", out)
	checkInstallerRefuses(c, "still open", allUninstall, "<nul")
	checkInstallerRefuses(c, "still open", installedUninstall, "<nul")
	checkMachine(c, "with a container open", driverStateScript, []string{"winluks True", "winext4 True", "btrfs True"})

	rc, out = runInstalledWinluks(c, "", "close --all")

	c.Expect(rc == 0, "E26: closing the container:\n%s", out)
	c.Detach("e26")

	// one of them on its own first, and then all from a prompt that is in a folder which gets removed
	mustRunInstaller(c, ext4Uninstall)
	checkMachine(c, "after uninstalling WinExt4", `Get-ChildItem C:\opt\volume-drivers | ForEach-Object Name`, []string{"winbtrfs", "winluks", "uninstall.bat"})

	rc, out = c.Run(`cmd /c 'cd /d `+luksPrograms+` && ..\..\uninstall.bat <nul 2>&1' | Out-String`, 10*time.Minute)

	c.Expect(rc == 0 && !strings.Contains(out, "===== winext4"), "E26: uninstalling the rest: exit code %d:\n%s", rc, out)
	c.Must(c.VM.Reboot(), "rebooting")
	checkAllGone(c)

	c.MustRunPS(oldInstallationScript, time.Minute)
	mustRunInstaller(c, allInstall, "--uid", "1000", "--allow-removable", "<nul")
	checkOldReplaced(c)
	c.Must(c.VM.Reboot(), "rebooting")
	c.Must(harness.CheckInstalled(c.Guest), "installing the drivers again")
}

func checkAllGone(c *harness.Ctx) {
	checkBtrfsMachine(c, "after uninstalling everything", false)

	t := &installers{c: c}

	t.checkMachine("after uninstalling everything", false)
	c.Expect(!t.hasTestSigning(), "E26: test signing is still on")

	left := strings.TrimSpace(c.MustRunPS(`Get-ChildItem -Recurse -Force C:\opt | ForEach-Object FullName
Get-ChildItem "$env:SystemRoot\System32\drivers\winluks.sys.old-*" | ForEach-Object FullName`, time.Minute))

	c.Expect(left == "", "E26: these files are still there:\n%s", left)
}
