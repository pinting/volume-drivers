// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "P9",
		Name:  "forced-writes",
		Bench: true,
		Run:   testForcedWriteCosts,
		Title: "what a forced write of 4 KiB to a fragmented file costs, in time and in writes to the disk",
	})
	harness.Register(harness.Test{
		ID:    "P10",
		Name:  "many-files",
		Bench: true,
		Run:   testManyFiles,
		Title: "creating, renaming, deleting and committing many small files (P10_FILES=60000)",
	})
	harness.Register(harness.Test{
		ID:    "P11",
		Name:  "fragmented",
		Bench: true,
		Run:   testFragmented,
		Title: "a nearly full volume whose free space is in many small pieces (P11_MB=1200)",
	})
	harness.Register(harness.Test{
		ID:    "P12",
		Name:  "big-directory",
		Bench: true,
		Run:   testBigDirectory,
		Title: "a directory with very many files (P12_FILES=200000)",
	})
}

func newCostsVolume(c *harness.Ctx, id string, size int64) *harness.Volume {
	return c.NewVolume(harness.VolumeSpec{ID: id, Size: size, Cached: true, FUA: true, NVMe: true})
}

// runCosts runs a command of costs.exe, and logs its results and what it has written to the disk.
func runCosts(c *harness.Ctx, v *harness.Volume, arguments string) {
	before := v.Cache.Stats()
	out := c.RunPS(fmt.Sprintf("& '%s' %s", c.Tool("costs.exe"), arguments), 30*time.Minute).Stdout
	after := v.Cache.Stats()

	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "RESULT ") || strings.HasPrefix(line, "FAILED ") {
			c.Logf("%s %s", c.Test.ID, strings.TrimSpace(line))
		}
	}

	c.Logf("%s RESULT disk: %d KiB written in %d writes, %d reads, %d flushes", c.Test.ID, (after.BytesWritten-before.BytesWritten)>>10,
		after.Writes-before.Writes, after.Reads-before.Reads, after.Flushes-before.Flushes)
	c.Expect(strings.Contains(out, "COSTS_OK"), "%s: costs.exe %s: %s", c.Test.ID, arguments, out)
}

func testForcedWriteCosts(c *harness.Ctx) {
	v := newCostsVolume(c, "p9v", 900*MiB)

	runCosts(c, v, fmt.Sprintf(`prepare-overwrite %s:\`, v.Letter))

	for _, n := range []int{1, 200, 1000, 4000, 12000} {
		// fragments the file, whose changes are then committed together
		c.Logf("P9: %d more random writes", n)
		runCosts(c, v, fmt.Sprintf(`overwrite %s:\ %d`, v.Letter, n))
		c.Flush(v.Letter)
		time.Sleep(4 * time.Second)

		runCosts(c, v, fmt.Sprintf(`overwrite %s:\ 100 flush`, v.Letter))
	}

	v.Unplug()
	v.LastCheck()
}

func testManyFiles(c *harness.Ctx) {
	v := newCostsVolume(c, "p10v", 2048*MiB)
	stop := startProfile(c, os.Getenv("P10_PROF"))

	runCosts(c, v, fmt.Sprintf(`files %s:\m %d`, v.Letter, harness.GetEnvInt("P10_FILES", 60000)))
	stop()

	v.Unplug()
	v.LastCheck()
}

func testFragmented(c *harness.Ctx) {
	v := newCostsVolume(c, "p11v", 3072*MiB)
	stop := startProfile(c, os.Getenv("P11_PROF"))

	runCosts(c, v, fmt.Sprintf(`fragmented %s:\m %d`, v.Letter, harness.GetEnvInt("P11_MB", 1200)))
	stop()

	v.Unplug()
	v.LastCheck()
}

func testBigDirectory(c *harness.Ctx) {
	v := newCostsVolume(c, "p12v", 2048*MiB)
	count := harness.GetEnvInt("P12_FILES", 200000)

	runCosts(c, v, fmt.Sprintf(`make-directory %s:\m %d`, v.Letter, count))
	v.Remount()
	runCosts(c, v, fmt.Sprintf(`use-directory %s:\m %d`, v.Letter, count))

	v.Unplug()
	v.LastCheck()
}
