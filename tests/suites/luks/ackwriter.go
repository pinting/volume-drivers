// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"time"

	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
)

// ackWriter is a blktest that writes to a volume until its disk is removed, and logs each epoch
// that it has flushed.
type ackWriter struct {
	c        *harness.Ctx
	pid      int
	log      string // path in the guest, as for the other files
	output   string
	schedule *pattern.Schedule
}

func startAckWriter(c *harness.Ctx, id string, volume openVolume, seed uint64, payload int64) *ackWriter {
	const (
		ios        = 300
		maxSectors = 64
	)

	w := &ackWriter{
		c:        c,
		log:      c.Tool(id + "_ack.txt"),
		output:   c.Tool(id + "_out.txt"),
		schedule: pattern.NewSchedule(seed, payload, 4096, ios, maxSectors, 0),
	}

	c.Remove(w.log)

	run := guesttools.BlkRun{
		Device:     volume.device,
		Seed:       seed,
		Epochs:     100000,
		IOs:        ios,
		Threads:    8,
		MaxSectors: maxSectors,
		AckLog:     w.log,
	}

	w.pid = c.Spawn(c.Tool("blktest.exe")+" "+run.Args(), w.output)

	return w
}

// runFor waits for a while, and checks that it's still running afterwards.
func (w *ackWriter) runFor(duration time.Duration) {
	time.Sleep(duration)

	w.c.Expect(w.c.Guest.Alive(w.pid), "blktest stopped by itself:\n%s", report.Tail(w.c.ReadText(w.output), 1500))
}

// check checks that the decrypted payload contains all acknowledged epochs, and returns how many
// there were.
func (w *ackWriter) check(what, decrypted string) int {
	acked := guesttools.ParseLastAck(w.c.ReadText(w.log))

	w.c.Expect(acked > 0, "%s: no epoch was acknowledged before it", what)

	problems, err := w.schedule.CheckAfterCrash(decrypted, acked, 0)

	w.c.Must(err, "checking after %s", what)
	w.c.Expect(len(problems) == 0, "%s: acknowledged data lost or damaged (acked %d): %v", what, acked, cut(problems))

	return acked
}
