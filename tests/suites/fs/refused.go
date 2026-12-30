// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:     "F49",
		Name:   "refused-writes",
		Run:    testRefusedWrites,
		SkipOn: skipWindowsOwn,
		Title: "a disk refuses all writes while 48 MiB are waiting for it: forcing them to the disk ends with an error soon, other " +
			"files aren't held up, Windows lets go of the disk and what was on it before is still there",
	})
}

func skipWindowsOwn(fileSystem string, _ bool) string {
	if fileSystem == "ntfs" || fileSystem == "exfat" {
		return "NTFS holds up the other file for 47 s and Windows keeps the disk for more than 5 minutes"
	}

	return ""
}

//go:embed refused.ps1
var refusedScript string

var refusedTimes = regexp.MustCompile(`REFUSED all=(\d+) ms[^\n]*flush: (\w+)[\s\S]*OTHER longest=(\d+) ms`)

func testRefusedWrites(c *harness.Ctx) {
	const size = 512 * MiB

	files := image.Files{
		"big.bin":   pattern.Bytes(c.Seed, 1, 48*MiB),
		"other.bin": pattern.Bytes(c.Seed, 2, 5000),
		"kept.bin":  pattern.Bytes(c.Seed, 3, 777777),
	}
	v := c.NewVolume(harness.VolumeSpec{ID: "f49", Size: size, NVMe: true})

	copyFiles(c, v, files)
	v.Eject()

	v.Cache = c.CacheDisk("f49", v.Image, 4096)
	v.Insert()
	v.Cache.FailWrites(nbdcache.Range{Start: 0, End: 2 * size})

	started := time.Now()
	out := c.RunPS(fmt.Sprintf("& {\n%s\n} '%s' 2>&1 | Out-String -Width 300", refusedScript, v.Path("")), 15*time.Minute).Stdout

	c.Logf("F49: %s", strings.Join(strings.Fields(out), " "))

	unplugging := time.Now()

	v.UnplugDead()
	c.Logf("F49: Windows let go of the disk after %.1f s, %.1f s in all", time.Since(unplugging).Seconds(), time.Since(started).Seconds())
	v.Cache.Stop()
	v.Cache = nil

	times := refusedTimes.FindStringSubmatch(out)

	c.Expect(times != nil, "F49: %s", out)

	all, _ := strconv.Atoi(times[1])
	other, _ := strconv.Atoi(times[3])

	c.Expect(times[2] != "fine", "F49: forcing the data to the disk worked although it refused everything")
	c.Expect(all < 15000, "F49: it took %d ms until the program was told that the disk doesn't work", all)
	c.Expect(other < 10000, "F49: another file was held up for %d ms", other)

	v.Insert()
	checkFiles(c, v, image.Files{"kept.bin": files["kept.bin"]}, "after the disk refused writes")
	v.Eject()
	v.LastCheck()
}
