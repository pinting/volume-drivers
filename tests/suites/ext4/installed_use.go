// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

const installPassphrase = "e19 installers"

// runInstalledWinluks runs the winluks.exe that install.bat installed, passing it the passphrase if
// this isn't "".
func runInstalledWinluks(c *harness.Ctx, passphrase, args string) (int, string) {
	input := ""

	if passphrase != "" {
		input = vm.Quote(passphrase) + " | "
	}

	return c.Run(input+`& C:\opt\volume-drivers\winluks\bin\winluks.exe `+args+` 2>&1 | Out-String`, 5*time.Minute)
}

const installedFilesScript = `
$ErrorActionPreference = 'Stop'
[IO.File]::WriteAllText('{{l}}:\file.txt', 'written by the installed drivers')
New-Item -ItemType Directory '{{l}}:\dir' | Out-Null
$format = [IO.DriveInfo]::new('{{l}}').DriveFormat
if ($format -ne 'ext4') { throw "not ext4: $format" }`

// useContainer uses an ext4 volume in a LUKS container by means of the installed winluks.exe.
func (t *installers) useContainer() {
	c := t.c
	plain := makePartition(c, "e19", "", 128)

	c.Attach("e19r", plain.image, harness.DiskOpts{})
	c.Expect(!hasFileSystem(c, "ext4"),
		"E19: ext4 on a USB disk is mounted, though removable disks are to be left alone")

	c.Detach("e19r")

	container := c.CreateContainerWith("e19", luks.Default(), plain.size, plain.image, installPassphrase)
	letter := t.openContainer(c.Attach("e19", container.Path, harness.DiskOpts{NVMe: true}))

	c.MustRunPS(harness.RenderPS(installedFilesScript, map[string]string{"l": letter}), 2*time.Minute)

	// Uninstalling should be refused while the container is open, and installing again mustn't affect
	// it.
	checkInstallerRefuses(c, "still open", `C:\inst\luks\uninstall.bat`)
	t.installBoth()
	t.checkMachine("after installing over an open container", true)
	t.checkRemovableContainers()

	got := strings.TrimSpace(c.ReadText(letter + `:\file.txt`))

	c.Expect(got == "written by the installed drivers", "E19: the file in the open container reads %q", got)

	rc, out := runInstalledWinluks(c, "", "close --all")

	c.Expect(rc == 0, "E19: closing the container:\n%s", out)
	c.Detach("e19")

	decrypted := c.Decrypt(container)

	c.HostCheckFS(decrypted, "E19: the file system in the container")

	tree := readHostTree(c, decrypted, 512)

	for name, mode := range map[string]uint32{"file.txt": 0o640, "dir": 0o750} {
		entry := tree[name]

		c.Expect(entry != nil && entry.UID == 1000 && entry.GID == 1000 && entry.Perm == mode,
			"E19: %s is %+v on the host, expected owner 1000:1000 and mode %o", name, entry, mode)
	}
}

// openContainer opens the container on a disk and returns its drive letter.
func (t *installers) openContainer(disk int) string {
	rc, out := runInstalledWinluks(t.c, installPassphrase, fmt.Sprintf("open disk%d", disk))

	t.c.Expect(rc == 0, "E19: opening the container:\n%s", out)

	status := t.c.ReadStatus()

	for _, word := range strings.Fields(status) {
		if len(word) == 2 && word[1] == ':' && word[0] >= 'D' && word[0] <= 'Z' {
			return word[:1]
		}
	}

	t.c.Fatalf("E19: the container has no drive letter:\n%s\n%s", out, status)

	return ""
}

// checkRemovableContainers opens containers on USB disks, which should only work if it was enabled
// by the last installation.
func (t *installers) checkRemovableContainers() {
	c := t.c
	container := c.CreateContainerWith("e19u", luks.Default(), 16<<20, "", installPassphrase)
	disk := c.Attach("e19u", container.Path, harness.DiskOpts{})

	for _, choice := range []struct {
		arg    string
		result int
	}{
		{arg: "<nul", result: 5},
		{arg: "--allow-removable", result: 0},
		{arg: "<nul", result: 0},
		{arg: "--no-removable", result: 5},
		{arg: "--allow-removable", result: 0},
	} {
		mustRunInstaller(c, luksInstall, choice.arg)

		rc, out := runInstalledWinluks(c, installPassphrase, fmt.Sprintf("open disk%d --no-letter", disk))

		c.Expect(rc == choice.result, "E19: a container on a USB disk after install.bat %s: exit code %d, expected %d:\n%s",
			choice.arg, rc, choice.result, out)

		if rc == 0 {
			rc, out = runInstalledWinluks(c, "", fmt.Sprintf("close disk%d", disk))

			c.Expect(rc == 0, "E19: closing the container on the USB disk:\n%s", out)
		}
	}

	c.Detach("e19u")
}
