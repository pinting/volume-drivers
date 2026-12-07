// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:         "F13",
		Name:       "large-volume",
		Run:        largeVolume,
		OnlyEnc:    "luks",
		OnlyEncWhy: "plain disks use MBR, which caps at 2 TiB",
		Title:      "3 TiB volume: format, write, chkdsk, and verify on-disk structures at both ends from the host",
	})
}

func largeVolume(c *harness.Ctx) {
	const size = 3 * TiB
	v := c.NewVolume(harness.VolumeSpec{
		ID:     "f13",
		Size:   size,
		Format: luks.LUKS2("aes-xts-plain64", 512, 4096),
	})
	c.MustPS("Set-Content -LiteralPath "+v.Path("big.txt")+" -Value 'on a 3 TiB volume'", 2*time.Minute)
	c.ExpectChkdsk(v.Letter)

	v.Unmount()
	v.Unplug()
	c.Must(c.FS.VerifyLayout(v.HostRead, size, v.Container.Sector), "%s layout on 3 TiB volume", c.FS.Windows())
	v.Done()
}
