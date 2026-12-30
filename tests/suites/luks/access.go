// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"strings"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

// usageError is the exit code of winluks.exe for arguments that it doesn't accept.
const usageError = 1

func init() {
	register(harness.Test{
		ID:   "L8",
		Name: "access",
		Run:  testAccess,
		Title: "access control: standard users can't control the driver, close volumes or read the decrypted volume raw; the " +
			"ciphertext disk is exclusive while unlocked, even for administrators",
	})
}

func testAccess(c *harness.Ctx) {
	container := c.CreateContainer("l8", luks.Default(), 64*MiB, "")

	c.ProtectHeader(container)

	disk := c.Attach("l8", container.Path, harness.DiskOpts{})
	letter := c.NextLetter()
	opened := c.Open(fmt.Sprintf("disk%d", disk), passphrase, "--letter "+letter)
	device := guesttools.GetVolumeDevice(opened.Volume)

	checkStandardUser(c, letter, device)

	out := c.TryOpen(c.Guest, device, "Read")

	c.Expect(strings.Contains(out, "OPENED"), "an administrator can't read the decrypted volume: %s", out)

	// While the volume is unlocked the encrypted disk is opened exclusively, so nobody else can write
	// to it.
	drive := fmt.Sprintf(`\\.\PhysicalDrive%d`, disk)
	out = c.TryOpen(c.Guest, drive, "ReadWrite")

	c.Expect(strings.Contains(out, "DENIED"), "an administrator opened the ciphertext disk for writing while it was unlocked: %s", out)
	c.Close(letter + ":")

	out = c.TryOpen(c.Guest, drive, "ReadWrite")

	c.Expect(strings.Contains(out, "OPENED"), "the ciphertext disk stayed locked after close: %s", out)

	// Not a drive letter, but easy to type on many keyboards. The volume would be open without a usable one.
	code, out, err := c.Guest.Winluks(fmt.Sprintf("open disk%d --letter ([char]0xE9)", disk),
		vm.WinluksOpts{Passphrase: harness.Pass(passphrase)})

	c.Must(err, "winluks open")
	c.Expect(code == usageError, "winluks open accepted a letter with an accent as a drive letter: exit code %d: %s", code, out)
}

func checkStandardUser(c *harness.Ctx, letter, device string) {
	user := c.CreateStandardUser()
	out := c.TryOpen(user, `\\.\WinLuks`, "Read")

	c.Expect(strings.Contains(out, "DENIED"), "a standard user opened the control device: %s", out)

	code, out, err := user.Winluks("version", vm.WinluksOpts{})

	c.Must(err, "winluks as a standard user")
	c.Expect(code != 0, "a standard user could talk to the driver: %s", out)

	code, out, err = user.Winluks("close --all --force", vm.WinluksOpts{})

	c.Must(err, "winluks as a standard user")
	c.Expect(code != 0 && strings.Contains(c.ReadStatus(), "active"), "a standard user could close volumes: %s", out)

	for _, path := range []string{`\\.\` + letter + ":", device} {
		out := c.TryOpen(user, path, "Read")

		c.Expect(strings.Contains(out, "DENIED"), "a standard user read the decrypted volume raw through %s: %s", path, out)
	}
}
