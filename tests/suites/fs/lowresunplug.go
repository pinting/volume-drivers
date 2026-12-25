// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"math/rand/v2"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:           "F25",
		Name:         "lowres-unplug",
		Run:          testLowresUnplug,
		OnlyEnc:      "none",
		OnlyEncWhy:   "the file system's driver alone under the simulation, on a disk pulled while it works",
		OwnDriver:    true,
		LowResources: true,
		Title:        "low-resources simulation, surprise removal: F21's rounds on a plain disk pulled out while they run, plugged in and mounted again; failures allowed, crashes/hangs/garbage/corruption forbidden",
	})
}

// unplugRounds are F21's rounds on a plain disk that is pulled out while they run.
type unplugRounds struct {
	*metaRounds
	v      *harness.Volume
	mounts int
}

// testLowresUnplug pulls the disk out from under F21's rounds at a random moment, while allocations fail
// at random, and plugs it in again. Each round first checks every file the earlier rounds left, so a
// file that a pull left with another file's data or stale data shows; the host checks the file system
// at the end.
func testLowresUnplug(c *harness.Ctx) {
	const rounds = 30

	v := c.NewVolume(harness.VolumeSpec{ID: "lowresunplug", Size: 160 * MiB})

	c.WaitFaults()

	r := &unplugRounds{metaRounds: newMetaRounds(c, v.Letter), v: v}
	random := rand.New(rand.NewPCG(c.Seed, 25))

	for round := range rounds {
		// (the volume is mounted at first)
		if round > 0 && !r.mount(round) {
			continue
		}

		r.mounts++

		r.pull(round, time.Duration(1000+random.IntN(14000))*time.Millisecond)
	}

	r.failures.log(c)
	c.Logf("low resources, surprise removal: %d/%d mounts and pulls, %d file checks, %d allocations failed",
		r.mounts, rounds, r.checked, c.ExpectFaults())

	c.Expect(r.mounts >= 5 && r.checked > 0, "too few mounts (%d) or file checks (%d)", r.mounts, r.checked)

	// at the end: what the pulls left checks out once more, after a mount (allocations still fail)
	mounted := wait.Until(5*time.Minute, 0, func() bool { return r.mount(1000) })

	c.Expect(mounted, "the volume could not be mounted at the end")
	r.run(1000)

	// a clean dismount: the host's checker doesn't replay a journal (ext4's, which the mount
	// replayed and the pulls left again), so the file system it checks must be clean
	err := wait.Tries(30, 2*time.Second, v.TryUnmount)

	c.Expect(err == nil, "the volume could not be dismounted at the end in 30 attempts: %v", err)
	v.Unplug()
	v.LastCheck()
}

// mount plugs the disk in and mounts it. If that fails, the disk goes again.
func (r *unplugRounds) mount(round int) bool {
	r.v.Plug()

	err := r.v.TryMount()

	if err == nil {
		return true
	}

	r.failures.add("mount", err.Error())
	r.c.Logf("round %d: mount failed (%s)", round, report.Head(err.Error(), 1500))
	r.v.Unplug()

	return false
}

// pull pulls the disk out after a while of the rounds' script.
func (r *unplugRounds) pull(round int, delay time.Duration) {
	finish := r.start(round)

	time.Sleep(delay)
	r.v.Unplug()

	out, ended := finish(10 * time.Minute)

	r.c.Expect(ended, "round %d: the rounds' script didn't end within 10 minutes of the disk's removal", round)
	r.c.Logf("round %d: the disk was pulled after %v, %d script run(s)", round, delay,
		strings.Count(out, "CHECKED (mounted)"))

	if i := strings.Index(out, "SCRIPT ERROR: "); i >= 0 {
		r.c.Logf("round %d: %s", round, report.Head(out[i:], 300))
	}

	r.judge(round, out)
}

// start runs the rounds' script again and again on its own connection, until the function it returns is called, which
// returns all it printed and whether it ended in time. Errors are only part of that: the test's goroutine alone may
// fail the test.
func (r *unplugRounds) start(seed int) func(limit time.Duration) (string, bool) {
	stop := make(chan struct{})
	done := make(chan string, 1)

	go func() {
		var all strings.Builder

		for i := 0; !isClosed(stop); i++ {
			result, err := r.c.Guest.RunPS(r.renderScript(seed*100+i), 10*time.Minute)

			all.WriteString(result.Stdout)

			if err != nil {
				all.WriteString("\nSCRIPT ERROR: " + err.Error() + "\n")
			}
		}

		done <- all.String()
	}()

	return func(limit time.Duration) (string, bool) {
		close(stop)

		select {
		case out := <-done:
			return out, true
		case <-time.After(limit):
			return "", false
		}
	}
}

func isClosed(channel <-chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}
