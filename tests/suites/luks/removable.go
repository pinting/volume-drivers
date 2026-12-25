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
	register(harness.Test{ID: "L13", Name: "removable", Run: removableRule,
		Title: "containers on USB and removable disks are refused, by winluks.exe and by the driver itself, unless WinLUKS " +
			"was installed with --allow-removable; internal disks always open"})
}

func removableRule(c *harness.Ctx) {
	ct := c.CreateContainer("l13", luks.Default(), 32*MiB, "")

	c.ProtectHeader(ct)
	c.Defer(func() { c.Must(enc.AllowRemovable(c.Guest, true), "allowing removable disks again") })

	allow := func(on bool) { c.Must(enc.AllowRemovable(c.Guest, on), "setting AllowRemovable") }

	for _, d := range []struct {
		what    string
		opts    harness.DiskOpts
		refused bool
	}{
		{"an internal disk", harness.DiskOpts{NVMe: true}, false},
		{"a USB disk", harness.DiskOpts{}, true},
		{"a removable USB disk", harness.DiskOpts{Removable: true}, true},
	} {
		n := c.Attach("l13", ct.Path, d.opts)
		dev := fmt.Sprintf("disk%d", n)

		allow(false)

		if d.refused {
			for _, env := range []map[string]string{nil, {"WINLUKS_TEST_SKIP_REMOVABLE_CHECK": "1"}} {
				rc, out := c.Winluks("open "+dev+" --no-letter", vm.WinluksOpts{Passphrase: harness.Pass(pw), Env: env})

				c.Expect(rc == 5 && strings.Contains(out, "--allow-removable"), "%s, environment %v: exit code %d, expected 5 and the reason:\n%s",
					d.what, env, rc, out)

				c.Expect(env != nil || !strings.Contains(out, "Enter passphrase"), "%s: asked for the passphrase first:\n%s", d.what, out)
			}

			c.ExpectNoneOpen(d.what + " was refused")

			rc, out := c.Winluks("open "+dev+" --test-passphrase", vm.WinluksOpts{Passphrase: harness.Pass(pw)})

			c.Expect(rc == 0, "%s: --test-passphrase: exit code %d:\n%s", d.what, rc, out)
			allow(true)
		}

		vol := c.Open(dev, pw, "--no-letter").Volume

		c.Close(fmt.Sprint(vol))
		c.Detach("l13")
	}
}
