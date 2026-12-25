// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F41",
		Name: "slow-disk",
		Run:  testSlowDisk,
		Title: "a big file copied to a slow USB stick, through the cache, while another program creates, rewrites, renames, lists " +
			"and deletes small files on it: nothing fails, nobody waits long, and everything is there",
	})
}

func testSlowDisk(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f41", Size: 2 * GiB})

	c.Must(c.VM.SlowWrites("f41", 12*1000*1000), "slowing down the disk")
	c.MustRunPS("New-Item -ItemType Directory "+v.Path("slow")+" | Out-Null", time.Minute)

	command := fmt.Sprintf("%s slow %s 1024 2>&1 | Out-String -Width 300", c.Tool("shared.exe"), v.Path("slow"))
	out := c.RunPS(command, 15*time.Minute).Stdout

	c.Logf("F41:\n%s", strings.TrimSpace(out))
	c.Must(c.VM.SlowWrites("f41", 0), "speeding it up again")
	c.Expect(strings.Contains(out, "SLOW_OK"), "F41: %s", out)

	for _, m := range regexp.MustCompile(`(\w+): .* ([\d.]+) s the longest`).FindAllStringSubmatch(out, -1) {
		// (Windows' cache keeps everybody waiting while one file fills it: 69 s here, on NTFS too if the disk isn't one
		// for quick removal. Windows' own drivers do as they please. A request that QEMU's USB stick loses, about one
		// in 20,000, is tried again by Windows after 21 s: event 153 in its log.)
		if t, _ := strconv.ParseFloat(m[2], 64); t > 45 && c.FS.Name() != "ntfs" && c.FS.Name() != "exfat" {
			c.Fatalf("F41: %s took %s s", m[1], m[2])
		}
	}

	checkSettled(c, v)
}
