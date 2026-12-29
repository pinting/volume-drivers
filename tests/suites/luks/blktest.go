// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

func runBlktest(c *harness.Ctx, args string, timeout time.Duration) string {
	_, out := c.Run(fmt.Sprintf(`& %s %s`, c.Tool("blktest.exe"), args), timeout)

	return out
}

// mustRunBlktest runs blktest's random writes on a volume, and fails the test if there are any
// errors.
func mustRunBlktest(c *harness.Ctx, what string, run guesttools.BlkRun) {
	out := runBlktest(c, run.PSArgs(), time.Hour)

	c.Expect(run.Passed(out), "%s: blktest failed:\n%s", what, report.Tail(out, 3000))
}

// checkEdges tests access at and beyond the end of a device, incorrect alignment, unusual buffers
// and large transfers.
func checkEdges(c *harness.Ctx, what, device string) string {
	out := runBlktest(c, guesttools.EdgeArgs(device), 10*time.Minute)

	c.Expect(strings.Contains(out, "BLKTEST_OK"), "%s: bounds/alignment checks failed:\n%s", what, out)

	return out
}

// region is a range on a device.
type region struct {
	offset int64
	size   int64
}

// patternSource describes which of blktest's data is in a region.
type patternSource struct {
	seed       uint64
	generation int
}

func (p patternSource) generate(r region) []byte {
	return pattern.Uniform(p.seed, uint64(r.offset/pattern.UnitSize), int(r.size/pattern.UnitSize), uint64(p.generation))
}

func writeRegion(c *harness.Ctx, what, device string, source patternSource, r region) {
	runRegion(c, what, device, source, "write", r)
}

func checkRegion(c *harness.Ctx, what, device string, source patternSource, r region) {
	runRegion(c, what, device, source, "check", r)
}

func runRegion(c *harness.Ctx, what, device string, source patternSource, verb string, r region) {
	args := guesttools.RegionArgs(device, source.seed, source.generation, verb, r.offset, r.size)
	out := runBlktest(c, args, 10*time.Minute)

	c.Expect(strings.Contains(out, "BLKTEST_OK"), "%s: %s of %d bytes at %d failed:\n%s",
		what, verb, r.size, r.offset, report.Tail(out, 1500))
}

// checkContent checks several places on a volume for the pattern with which its container was
// created. This shows that it's decrypted using the correct key, and that the payload starts at the
// right offset.
func checkContent(c *harness.Ctx, what, device string, seed uint64, size int64) {
	for _, offset := range []int64{0, size / 2, size - 64<<10} {
		checkRegion(c, what+": the container's data", device, patternSource{seed: seed}, region{offset: offset, size: 64 << 10})
	}
}

// checkOnHost decrypts a container using cryptsetup, and compares the payload with what a blktest
// run should have written, and with blktest's own map of the result.
func checkOnHost(c *harness.Ctx, container *luks.Container, schedule *pattern.Schedule, epochs int, mapText string) {
	generations, err := pattern.ParseGenMap(mapText)

	c.Must(err, "%s: reading blktest's map", container.Name)
	c.Expect(slices.Equal(generations, schedule.Replay(epochs)), "%s: blktest's final map differs from the host's replay", container.Name)

	decrypted := c.Decrypt(container)

	defer os.Remove(decrypted)

	problems, err := schedule.CheckAfterCrash(decrypted, epochs, 0)

	c.Must(err, "checking %s", container.Name)
	c.Expect(len(problems) == 0, "%s: the decrypted payload differs from the model: %v", container.Name, cut(problems))
}

// cut returns the first few problems, for use in a message.
func cut(problems []string) []string {
	return problems[:min(len(problems), 10)]
}

// holdDevice starts a program that keeps the raw device open for reading and writing (blktest
// hold), and returns its PID once the handle is open.
func holdDevice(c *harness.Ctx, device, name string) int {
	file := c.Tool(name + "_hold.txt")
	pid := c.Spawn(fmt.Sprintf("%s hold %s 600", c.Tool("blktest.exe"), device), file)
	holding := wait.Until(time.Minute, 100*time.Millisecond, func() bool {
		text := c.ReadText(file)

		c.Expect(!strings.Contains(text, "HOLD_FAILED") && c.Guest.Alive(pid), "couldn't hold %s open: %s", device, text)

		return strings.Contains(text, "HOLDING")
	})

	c.Expect(holding, "holding %s open: no answer", device)

	return pid
}
