// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"strings"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L13",
		Name: "removable",
		Run:  testRemovable,
		Title: "containers on USB and removable disks are refused, by winluks.exe and by the driver itself, unless WinLUKS " +
			"was installed with --allow-removable; internal disks always open",
	})
}

func testRemovable(c *harness.Ctx) {
	container := c.CreateContainer("l13", luks.Default(), 32*MiB, "")

	c.ProtectHeader(container)
	c.Defer(func() { allowRemovable(c, true) })

	for _, disk := range []struct {
		what    string
		opts    harness.DiskOpts
		refused bool
	}{
		{what: "an internal disk", opts: harness.DiskOpts{NVMe: true}},
		{what: "a USB disk", refused: true},
		{what: "a removable USB disk", opts: harness.DiskOpts{Removable: true}, refused: true},
	} {
		device := fmt.Sprintf("disk%d", c.Attach("l13", container.Path, disk.opts))

		allowRemovable(c, false)

		if disk.refused {
			checkRefused(c, disk.what, device)
			allowRemovable(c, true)
		}

		openDevice(c, device, "").close(c)
		c.Detach("l13")
	}
}

func allowRemovable(c *harness.Ctx, on bool) {
	c.Must(enc.AllowRemovable(c.Guest, on), "setting AllowRemovable to %v", on)
}

func checkRefused(c *harness.Ctx, what, device string) {
	code, out := c.Winluks("open "+device+" --no-letter", vm.WinluksOpts{Passphrase: harness.Pass(passphrase)})

	c.Expect(code == 5 && strings.Contains(out, "--allow-removable"), "%s: exit code %d, expected 5 and the reason:\n%s", what, code, out)
	c.Expect(!strings.Contains(out, "Enter passphrase"), "%s: asked for the passphrase first:\n%s", what, out)

	code, out = c.Winluks("open "+device+" --no-letter", vm.WinluksOpts{
		Passphrase: harness.Pass(passphrase),
		Env:        map[string]string{"WINLUKS_TEST_SKIP_REMOVABLE_CHECK": "1"},
	})

	c.Expect(code == 5 && strings.Contains(out, "--allow-removable"), "%s: the driver: exit code %d, expected 5 and the reason:\n%s",
		what, code, out)

	c.ExpectNoneOpen(what + " was refused")

	code, out = c.Winluks("open "+device+" --test-passphrase", vm.WinluksOpts{Passphrase: harness.Pass(passphrase)})

	c.Expect(code == 0, "%s: --test-passphrase: exit code %d:\n%s", what, code, out)
}
