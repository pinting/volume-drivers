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
		Run:       testWriteThrough,
		Needs:     hasJournal,
		NeedsWhat: "metadata journal",
		Title:     "FlushFileBuffers, FILE_FLAG_WRITE_THROUGH and MOVEFILE_WRITE_THROUGH: what the call has done is on the disk when it returns",
	})

	harness.Register(harness.Test{
		ID:    "F4",
		Name:  "flush",
		Run:   testFlush,
		Title: "flush propagation: FlushFileBuffers and write-through reach the disk's volatile cache; dismount flushes pending writes",
	})

	harness.Register(harness.Test{
		ID:        "F5",
		Name:      "power-cut",
		Run:       testPowerCut,
		Reboots:   true,
		Needs:     hasJournal,
		NeedsWhat: "metadata journal",
		Title:     "power cut with volatile disk cache under acknowledged file operations: every acknowledged op survives and volume stays consistent",
	})
}

// testWriteThrough copies the disk without the contents of its cache right after a change, which is
// what would be left after a power cut. Each copy is mounted later, and has to contain the complete
// change.
func testWriteThrough(c *harness.Ctx) {
	// disks with a cache don't have the quick removal policy, so changes don't get committed soon
	// afterwards by themselves
	v := c.NewVolume(harness.VolumeSpec{ID: "f33", Size: 256 * MiB, Cached: true})

	changeThrough(c, v, "prepare")

	changes := strings.Fields(c.MustRunPS(c.Tool("through.exe")+" list", time.Minute))

	for _, change := range changes {
		changeThrough(c, v, change)
		c.Must(v.Cache.CopyMedium(c.Path("f33_"+change+".img")), "copying the disk")
	}

	v.Eject()

	v.Cache = nil // from now on use the image file directly
	var lost []string

	for i, change := range changes {
		c.Must(os.Rename(c.Path("f33_"+change+".img"), v.Image), "bringing back the copy")
		v.Insert()

		states := readThrough(c, v)

		c.Expect(len(states) == len(changes), "F33: after %s: %v", change, states)
		c.Logf("F33: %s: %s", change, states[change])

		// Nobody has asked for this one to be on the disk, but it can't be half done.
		if states[change] != "done" && change != "save" {
			lost = append(lost, change+" "+states[change])
		}

		// Earlier changes can have been lost but not damaged, and later ones can't be there.
		for j, other := range changes {
			state := states[other]

			c.Expect(state != "damaged" && (j <= i || state == "not done"),
				"F33: after %s, %s is %s", change, other, state)
		}

		v.CheckOut()
	}

	c.Expect(len(lost) == 0, "F33: a power cut right after the call would have undone: %s", strings.Join(lost, ", "))
	v.Done()
}

func changeThrough(c *harness.Ctx, v *harness.Volume, change string) {
	out := runThrough(c, v, change)

	c.Expect(out == "THROUGH_OK", "F33: %s: %s", change, out)
}

// readThrough returns the state of each change on the volume.
func readThrough(c *harness.Ctx, v *harness.Volume) map[string]string {
	states := map[string]string{}

	for _, line := range strings.Split(runThrough(c, v, "check"), "\n") {
		change, state, _ := strings.Cut(strings.TrimSpace(line), ": ")
		states[change] = state
	}

	return states
}

func runThrough(c *harness.Ctx, v *harness.Volume, verb string) string {
	command := fmt.Sprintf("%s %s %s: 2>&1 | Out-String", c.Tool("through.exe"), verb, v.Letter)

	return strings.TrimSpace(c.RunPS(command, 5*time.Minute).Stdout)
}

func testFlush(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f4", Size: 128 * MiB, Cached: true, FUA: true})

	time.Sleep(3 * time.Second) // mounting might still be writing something

	checkFlushedFile(c, v)
	checkWrittenThrough(c, v)
	checkDismount(c, v)
	v.Unplug()
	v.LastCheck()
}

// checkFlushedFile checks that FlushFileBuffers flushes the disk's cache.
func checkFlushedFile(c *harness.Ctx, v *harness.Volume) {
	before := v.Cache.Stats()

	c.MustRunPS(harness.RenderPS(`
$f = [IO.File]::Open('{{path}}', 'Create', 'ReadWrite', 'None')
$buf = New-Object byte[] 1048576
$f.Write($buf, 0, $buf.Length)
$f.Flush($true)
$f.Close()
`, map[string]string{"path": v.Path("flushme.bin")}), 0)

	after := v.Cache.Stats()

	c.Expect(after.Flushes > before.Flushes, "FlushFileBuffers did not reach the disk: %+v -> %+v", before, after)
	c.Logf("file flush: flushes %d -> %d, pending atoms %d", before.Flushes, after.Flushes, after.PendingAtoms)
}

// checkWrittenThrough checks that writes with FILE_FLAG_WRITE_THROUGH reach the disk using FUA or a
// flush.
func checkWrittenThrough(c *harness.Ctx, v *harness.Volume) {
	before := v.Cache.Stats()
	out := c.MustRunPS(harness.RenderPS(`
$f = New-Object IO.FileStream('{{path}}', [IO.FileMode]::Create, [IO.FileAccess]::ReadWrite,
    [IO.FileShare]::None, 4096, [IO.FileOptions]::WriteThrough)
$buf = New-Object byte[] 262144
$f.Write($buf, 0, $buf.Length)
$f.Close()
'WT_OK'
`, map[string]string{"path": v.Path("wt.bin")}), 0)

	c.Expect(strings.Contains(out, "WT_OK"), "write-through write failed: %s", out)

	after := v.Cache.Stats()

	c.Logf("write-through: FUA %d -> %d, flushes %d -> %d, pending atoms %d",
		before.FUAWrites, after.FUAWrites, before.Flushes, after.Flushes, after.PendingAtoms)

	c.Expect(after.FUAWrites > before.FUAWrites || after.Flushes > before.Flushes,
		"write-through reached disk neither as FUA nor flush: %+v -> %+v", before, after)
}

// checkDismount checks that dismounting normally flushes the disk. This writes something first, as
// after a write-through there might not be anything left to flush.
func checkDismount(c *harness.Ctx, v *harness.Volume) {
	before := v.Cache.Stats()

	c.MustRunPS(harness.RenderPS(`[IO.File]::WriteAllBytes('{{path}}', (New-Object byte[] 1048576))`,
		map[string]string{"path": v.Path("unflushed.bin")}), 0)

	v.Unmount()

	after := v.Cache.Stats()

	if v.Encrypted() {
		c.Expect(after.PendingAtoms == 0, "unflushed atoms left after closing encrypted volume: %+v", after)
	} else {
		c.Logf("plain disk offlined: %d atom(s) remaining in disk volatile cache", after.PendingAtoms)
	}

	c.Expect(after.BytesWritten-before.BytesWritten >= MiB,
		"dismount did not write the last file: %+v -> %+v", before, after)

	c.Expect(after.Flushes > before.Flushes, "dismount did not flush the disk: %+v -> %+v", before, after)
}

func testPowerCut(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f5", Size: 4 * GiB, Cached: true})
	seed := c.Seed + 4242
	// Run these at the same time. If a file is written with write-through during the commit of another
	// thread, this has to wait for the commit.
	journals := []*Journal{StartJournal(c, v, "journal", "j", seed), StartJournal(c, v, "through", "t", seed+1)}

	time.Sleep(20 * time.Second) // these can write over 100 MB per second

	for _, j := range journals {
		j.ExpectRunning()
	}

	res, err := c.VM.PowerCut([]*nbdcache.Server{v.Cache}, seed, 0.5)

	c.Must(err, "power cut")
	c.Logf("power cut: %v", res)

	v.Rediscover()
	v.Mount()

	for _, j := range journals {
		j.Check()
	}

	c.ExpectChkdsk(v.Letter)
	v.Eject()
	v.Cache.Stop()
	v.LastCheck()
}
