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
		Title:   "uninstall.bat removes all three drivers and test signing, but nothing while a container is open; they can be installed again",
	})
}

const (
	allInstall   = `C:\install\install.bat`
	allUninstall = `C:\install\uninstall.bat`
	// the copy made by install.bat, for those who have deleted the folder
	installedUninstall = `C:\opt\bin\uninstall-volume-drivers.bat`
)

// driverStateScript prints which of the drivers are installed.
const driverStateScript = `foreach ($s in 'winluks','winext4','btrfs') { "$s " + [bool](Get-Service $s -ErrorAction SilentlyContinue) }`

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

	mustRunInstaller(c, allUninstall, "<nul")
	c.Must(c.VM.Reboot(), "rebooting")
	checkAllGone(c)

	mustRunInstaller(c, allInstall, "--uid", "1000", "--allow-removable", "<nul")
	c.Must(c.VM.Reboot(), "rebooting")
	c.Must(harness.CheckInstalled(c.Guest), "installing the drivers again")
}

func checkAllGone(c *harness.Ctx) {
	checkBtrfsMachine(c, "after uninstalling everything", false)

	t := &installers{c: c}

	t.checkMachine("after uninstalling everything", false)
	c.Expect(!t.hasTestSigning(), "E26: test signing is still on")

	left := strings.TrimSpace(c.MustRunPS(`Get-ChildItem -Recurse -Force C:\opt\bin | ForEach-Object FullName
Get-ChildItem "$env:SystemRoot\System32\drivers\winluks.sys.old-*" | ForEach-Object FullName`, time.Minute))

	c.Expect(left == "", "E26: these files are still there:\n%s", left)
}
