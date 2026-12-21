// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"math/rand"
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
		Run:          lowresUnplug,
		OnlyEnc:      "none",
		OnlyEncWhy:   "the file system's driver alone under the simulation, on a disk pulled while it works",
		OwnDriver:    true,
		LowResources: true,
		Title:        "low-resources simulation, surprise removal: F21's rounds on a plain disk pulled out while they run, plugged in and mounted again; failures allowed, crashes/hangs/garbage/corruption forbidden",
	})
}

// lowresUnplug pulls the disk out from under F21's rounds at a random moment, while allocations fail
// at random, and plugs it in again. Each round first checks every file the earlier rounds left, so a
// file that a pull left with another file's data or stale data shows; the host checks the file system
// at the end.
func lowresUnplug(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "lowresunplug", Size: 160 * MiB})
	c.WaitFaults()

	r := newLRMRounds(c, v.Letter)
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	plugged, mounted := true, true
	mounts, pulled := 0, 0

	for round := 0; round < 30; round++ {
		if !plugged {
			v.Plug()
			plugged = true
		}
		if !mounted {
			if err := v.TryMount(); err != nil {
				r.failures.add("mount", err.Error())
				c.Logf("round %d: mount failed (%s)", round, report.Head(err.Error(), 1500))
				v.Unplug()
				plugged = false
				continue
			}
			mounted = true
		}
		mounts++

		// the rounds' script runs again and again on its own connection until the disk is pulled; its
		// errors are only logged (the main goroutine alone may fail the test)
		stop := make(chan struct{})
		done := make(chan string, 1)
		go func(seed int) {
			var all strings.Builder
			for k := 0; ; k++ {
				res, err := c.G.PS(r.script(seed*100+k), 10*time.Minute)
				all.WriteString(res.Stdout)
				if err != nil {
					all.WriteString("\nSCRIPT ERROR: " + err.Error() + "\n")
				}
				select {
				case <-stop:
					done <- all.String()
					return
				default:
				}
			}
		}(round)

		delay := time.Duration(1000+rng.Intn(14000)) * time.Millisecond
		time.Sleep(delay)
		v.Unplug()
		close(stop)
		var out string
		select {
		case out = <-done:
		case <-time.After(10 * time.Minute):
			c.Expect(false, "round %d: the rounds' script didn't end within 10 minutes of the disk's removal", round)
			return
		}
		pulled++
		c.Logf("round %d: the disk was pulled after %v, %d script run(s)", round, delay, strings.Count(out, "CHECKED (mounted)"))
		plugged, mounted = false, false
		if i := strings.Index(out, "SCRIPT ERROR: "); i >= 0 {
			c.Logf("round %d: %s", round, report.Head(out[i:], 300))
		}
		r.judge(round, out)
	}

	r.failures.log(c)
	c.Logf("low resources, surprise removal: %d/30 mounts, %d pulls, %d file checks", mounts, pulled, r.checked)
	c.Expect(mounts >= 5 && r.checked > 0, "too few mounts (%d) or file checks (%d)", mounts, r.checked)

	// at the end: what the pulls left checks out once more, after a mount (allocations still fail)
	if !plugged {
		v.Plug()
	}
	err := wait.Tries(20, 0, func() error {
		err := v.TryMount()
		if err != nil {
			v.Unplug()
			v.Plug()
		}
		return err
	})
	c.Expect(err == nil, "mounting the volume at the end: %v", err)
	r.run(1000)
	// a clean dismount: the host's checker doesn't replay a journal (ext4's, which the mount
	// replayed and the pulls left again), so the file system it checks must be clean
	err = wait.Tries(30, 2*time.Second, v.TryUnmount)
	c.Expect(err == nil, "the volume could not be dismounted at the end in 30 attempts: %v", err)
	v.Unplug()
	v.HostCheck()
	v.Done()
}
