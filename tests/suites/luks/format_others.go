// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"volume-drivers.test/internal/formatting"
	"volume-drivers.test/internal/harness"
)

// These check that winluks format leaves everything else alone.

func init() {
	register(harness.Test{
		ID:    "L17",
		Name:  "format-layouts",
		Run:   func(c *harness.Ctx) { formatting.CheckLayouts(c, formatting.Winluks) },
		Title: "winluks format on partitions without gaps between them, logical ones and those with sectors of 4 KiB: no other byte of the disk changes, including the partition tables",
	})
	register(harness.Test{
		ID:    "L18",
		Name:  "format-neighbours",
		Run:   func(c *harness.Ctx) { formatting.CheckNeighbours(c, formatting.Winluks) },
		Title: "winluks format while programs write to NTFS, ext4, Btrfs and a container on the partitions before and after: their files are fine on the host, and formatting any of them or a part of a Btrfs volume is refused",
	})
	register(harness.Test{
		ID:    "L19",
		Name:  "format-swapped",
		Run:   func(c *harness.Ctx) { formatting.CheckSwapped(c, formatting.Winluks) },
		Title: "winluks format after another disk has got the number, or another volume the drive letter, while it was asking: the other one isn't formatted",
	})
	register(harness.Test{
		ID:    "L20",
		Name:  "format-power-cuts",
		Run:   func(c *harness.Ctx) { formatting.CheckPowerCuts(c, formatting.Winluks) },
		Title: "a power cut at any time while winluks format is running: there's either no volume yet or one without errors, which stays once the program is done",
	})
}
