// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package luks holds the tests of the LUKS layer: the decrypted block device itself, used
// raw (no file system on it). Data is written and checked with blktest's deterministic
// pattern and verified on the host by cryptsetup's own decryption.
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

const (
	MiB = 1 << 20
	GiB = 1 << 30
	TiB = 1 << 40
	pw  = harness.Passphrase
)

// register registers a pure LUKS raw-block test (no file system: fs=none, enc=luks).
func register(t harness.Test) {
	t.RawBlock = true
	t.OnlyEnc = "luks"

	harness.Register(t)
}

func blktest(c *harness.Ctx, args string, timeout time.Duration) string {
	_, out := c.Run(fmt.Sprintf(`& %s %s`, c.Tool("blktest.exe"), args), timeout)

	return out
}

// runBlk runs a blktest run on a volume and fails unless it ends cleanly.
func runBlk(c *harness.Ctx, what string, b guesttools.BlkRun) string {
	out := blktest(c, b.PSArgs(), time.Hour)

	c.Expect(b.Passed(out), "%s: blktest failed:\n%s", what, report.Tail(out, 3000))

	return out
}

// region has blktest write or check a part of a device, and fails unless it goes well.
func region(c *harness.Ctx, what, dev string, seed uint64, gen int, verb string, off, n int64) {
	out := blktest(c, guesttools.RegionArgs(dev, seed, gen, verb, off, n), 10*time.Minute)

	c.Expect(strings.Contains(out, "BLKTEST_OK"), "%s: %s of %d bytes at %d failed:\n%s", what, verb, n, off, report.Tail(out, 1500))
}

// checkPattern checks that a volume reads blktest's generation-0 pattern at a few places:
// the right key decrypts it, and the payload starts where it should.
func checkPattern(c *harness.Ctx, what string, vol int, seed uint64, size int64) {
	dev := guesttools.GetVolumeDevice(vol)

	for _, r := range [][2]int64{{0, 64 << 10}, {size / 2, 64 << 10}, {size - 64<<10, 64 << 10}} {
		region(c, what+": the container's data", dev, seed, 0, "check", r[0], r[1])
	}
}

// hostVerifyBlk decrypts a container with cryptsetup and checks its payload against the
// replayed schedule of a blktest run (and against blktest's own final map, if given).
func hostVerifyBlk(c *harness.Ctx, ct *luks.Container, s *pattern.Schedule, epochs int, mapText string) {
	out := c.Decrypt(ct)

	defer os.Remove(out)

	if mapText != "" {
		gens, err := pattern.ParseGenMap(mapText)

		c.Must(err, "%s: reading blktest's map", ct.Name)
		c.Expect(slices.Equal(gens, s.Replay(epochs)), "%s: blktest's final map differs from the host's replay", ct.Name)
	}

	problems, err := s.CheckAfterCrash(out, epochs, 0)

	c.Must(err, "checking %s", ct.Name)
	c.Expect(len(problems) == 0, "%s: the decrypted payload differs from the model: %v", ct.Name, head(problems, 10))
}

func head[T any](s []T, n int) []T {
	if len(s) > n {
		return s[:n]
	}

	return s
}

// sectorOf is the sector size of a volume on a disk: the larger of the two.
func sectorOf(ct *luks.Container, diskSector int) int {
	return max(ct.Sector, diskSector)
}

// holdRaw starts a process that keeps the raw device open for reading and writing (blktest
// hold) and returns its pid once the handle is open.
func holdRaw(c *harness.Ctx, dev, name string) int {
	out := c.Tool(name + "_hold.txt")
	pid := c.Spawn(fmt.Sprintf("%s hold %s 600", c.Tool("blktest.exe"), dev), out)
	holding := wait.Until(time.Minute, 100*time.Millisecond, func() bool {
		text := c.ReadText(out)

		c.Expect(!strings.Contains(text, "HOLD_FAILED") && c.Guest.Alive(pid), "couldn't hold %s open: %s", dev, text)

		return strings.Contains(text, "HOLDING")
	})

	c.Expect(holding, "holding %s open: no answer", dev)

	return pid
}

// ackWriter is a blktest that writes to a volume until its disk goes away, and logs each epoch it has flushed.
type ackWriter struct {
	c        *harness.Ctx
	pid      int
	ack, out string // its files in the guest
	schedule *pattern.Schedule
}

func startAckWriter(c *harness.Ctx, id string, vol int, seed uint64, payload int64) *ackWriter {
	const ios, maxSectors = 300, 64
	w := &ackWriter{c: c, ack: c.Tool(id + "_ack.txt"), out: c.Tool(id + "_out.txt"),
		schedule: pattern.NewSchedule(seed, payload, 4096, ios, maxSectors, 0)}

	c.Remove(w.ack)

	b := guesttools.BlkRun{Device: guesttools.GetVolumeDevice(vol), Seed: seed, Epochs: 100000, IOs: ios, Threads: 8, MaxSectors: maxSectors, AckLog: w.ack}
	w.pid = c.Spawn(c.Tool("blktest.exe")+" "+b.Args(), w.out)

	return w
}

// runFor lets it write for a while, and checks that it still does afterwards.
func (w *ackWriter) runFor(d time.Duration) {
	time.Sleep(d)
	w.c.Expect(w.c.Guest.Alive(w.pid), "blktest stopped by itself:\n%s", report.Tail(w.c.ReadText(w.out), 1500))
}

// verify checks that the decrypted payload holds every acknowledged epoch, and returns how many there were.
func (w *ackWriter) verify(what, img string) (acked int) {
	acked = guesttools.ParseLastAck(w.c.ReadText(w.ack))

	w.c.Expect(acked > 0, "%s: no epoch was acknowledged before it", what)

	problems, err := w.schedule.CheckAfterCrash(img, acked, 0)

	w.c.Must(err, "checking after %s", what)
	w.c.Expect(len(problems) == 0, "%s: acknowledged data lost or damaged (acked %d): %v", what, acked, head(problems, 10))

	return acked
}
