// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:        "F33",
		Name:      "write-through",
		Run:       throughFS,
		Needs:     journaled,
		NeedsWhat: "metadata journal",
		Title:     "FlushFileBuffers, FILE_FLAG_WRITE_THROUGH and MOVEFILE_WRITE_THROUGH: what the call has done is on the disk when it returns",
	})
	harness.Register(harness.Test{
		ID:    "F4",
		Name:  "flush",
		Run:   flushFS,
		Title: "flush propagation: FlushFileBuffers and write-through reach the disk's volatile cache; dismount flushes pending writes",
	})
	harness.Register(harness.Test{
		ID:        "F5",
		Name:      "power-cut",
		Run:       powerCutFS,
		Reboots:   true,
		Needs:     journaled,
		NeedsWhat: "metadata journal",
		Title:     "power cut with volatile disk cache under acknowledged file operations: every acknowledged op survives and volume stays consistent",
	})
}

// throughFS: a copy of the disk without its cache's content, taken right after a change, is what a
// power cut would have left. Each is mounted later: the change has to be there, and whole.
func throughFS(c *harness.Ctx) {
	tool := c.Tool("through.exe")
	run := func(what string, v *harness.Volume) string {
		out := strings.TrimSpace(c.PS(fmt.Sprintf("%s %s %s: 2>&1 | Out-String", tool, what, v.Letter), 5*time.Minute).Stdout)
		c.Expect(what == "check" || out == "THROUGH_OK", "F33: %s: %s", what, out)
		return out
	}
	// (a cached disk isn't one for quick removal: nothing is committed soon after a change of its own accord)
	v := c.NewVolume(harness.VolumeSpec{ID: "f33", Size: 256 * MiB, Cached: true})
	run("prepare", v)
	changes := strings.Fields(c.MustPS(tool+" list", time.Minute))
	copies := make([]string, len(changes))
	for i, change := range changes {
		copies[i] = c.Path("f33_" + change + ".img")
		run(change, v)
		c.Must(v.Cache.Medium(copies[i]), "copying the disk")
	}
	v.Unmount()
	v.Unplug()

	v.Cache = nil // from here on the disk is the image file
	var lost []string
	for i, change := range changes {
		c.Must(os.Rename(copies[i], v.Image), "bringing back the copy")
		v.Plug()
		v.Mount()
		state := map[string]string{}
		for _, l := range strings.Split(run("check", v), "\n") {
			name, s, _ := strings.Cut(strings.TrimSpace(l), ": ")
			state[name] = s
		}
		c.Expect(len(state) == len(changes), "F33: after %s: %v", change, state)
		c.Logf("F33: %s: %s", change, state[change])
		if state[change] != "done" {
			lost = append(lost, change+" "+state[change])
		}
		for j, other := range changes {
			// what was made before it may have been lost, but not damaged; what came after can't be there
			if s := state[other]; s == "damaged" || j > i && s != "not done" {
				c.Fatalf("F33: after %s, %s is %s", change, other, s)
			}
		}
		v.CheckOut()
	}
	c.Expect(len(lost) == 0, "F33: a power cut right after the call would have undone: %s", strings.Join(lost, ", "))
	v.Done()
}

func flushFS(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f4", Size: 128 * MiB, Cached: true})
	cache := v.Cache
	time.Sleep(3 * time.Second)

	// 1. FlushFileBuffers must propagate a cache flush down to the disk.
	s0 := cache.Stats()
	c.MustPS(harness.RenderPS(`
$f = [IO.File]::Open('{{path}}', 'Create', 'ReadWrite', 'None')
$buf = New-Object byte[] 1048576
$f.Write($buf, 0, $buf.Length)
$f.Flush($true)
$f.Close()
`, map[string]string{"path": v.Path("flushme.bin")}), 0)
	s1 := cache.Stats()
	c.Expect(s1.Flushes > s0.Flushes, "FlushFileBuffers did not reach the disk: %+v -> %+v", s0, s1)
	c.Logf("file flush: flushes %d -> %d, pending atoms %d", s0.Flushes, s1.Flushes, s1.PendingAtoms)

	// 2. FILE_FLAG_WRITE_THROUGH must reach the disk as FUA or with a flush.
	out := c.MustPS(harness.RenderPS(`
$f = New-Object IO.FileStream('{{path}}', [IO.FileMode]::Create, [IO.FileAccess]::ReadWrite,
    [IO.FileShare]::None, 4096, [IO.FileOptions]::WriteThrough)
$buf = New-Object byte[] 262144
$f.Write($buf, 0, $buf.Length)
$f.Close()
'WT_OK'
`, map[string]string{"path": v.Path("wt.bin")}), 0)
	c.Expect(strings.Contains(out, "WT_OK"), "write-through write failed: %s", out)
	s2 := cache.Stats()
	c.Logf("write-through: FUA %d -> %d, flushes %d -> %d, pending atoms %d",
		s1.FUAWrites, s2.FUAWrites, s1.Flushes, s2.Flushes, s2.PendingAtoms)
	c.Expect(s2.FUAWrites > s1.FUAWrites || s2.Flushes > s1.Flushes,
		"write-through reached disk neither as FUA nor flush: %+v -> %+v", s1, s2)

	// 3. Clean unmount must flush the disk. It needs something to flush: the write-through may have left nothing.
	c.MustPS(harness.RenderPS(`[IO.File]::WriteAllBytes('{{path}}', (New-Object byte[] 1048576))`,
		map[string]string{"path": v.Path("unflushed.bin")}), 0)
	v.Unmount()
	s3 := cache.Stats()
	if v.Encrypted() {
		c.Expect(s3.PendingAtoms == 0, "unflushed atoms left after closing encrypted volume: %+v", s3)
	} else {
		c.Logf("plain disk offlined: %d atom(s) remaining in disk volatile cache", s3.PendingAtoms)
	}
	c.Expect(s3.BytesWritten-s2.BytesWritten >= 1<<20, "dismount did not write the last file: %+v -> %+v", s2, s3)
	c.Expect(s3.Flushes > s2.Flushes, "dismount did not flush the disk: %+v -> %+v", s2, s3)

	v.Unplug()
	v.HostCheck()
	v.Done()
}

func powerCutFS(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f5", Size: 4 * GiB, Cached: true})
	seed := c.Seed + 4242
	// at once: a file that's written through while another thread's commit is under way has to wait for that commit
	journals := []*Journal{StartJournal(c, v, "journal", "j", seed), StartJournal(c, v, "through", "t", seed+1)}
	time.Sleep(20 * time.Second) // (each of these seconds can write over 100 MB)
	for _, j := range journals {
		j.ExpectRunning()
	}

	res, err := c.VM.PowerCut([]*nbdcache.Server{v.Cache}, seed, 0.5, 15*time.Minute)
	c.Must(err, "power cut")
	c.Logf("power cut: %v", res)

	v.Rediscover()
	v.Mount()
	for _, j := range journals {
		j.Check()
	}

	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.Cache.Stop()
	v.HostCheck()
	v.Done()
}
