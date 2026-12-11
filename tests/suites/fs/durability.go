// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
)

func init() {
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
	lazy := c.FS.Caps().LazyFlush // (known)
	c.Expect(lazy || s1.Flushes > s0.Flushes, "FlushFileBuffers did not reach the disk: %+v -> %+v", s0, s1)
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
	c.Expect(lazy || s2.FUAWrites > s1.FUAWrites || s2.Flushes > s1.Flushes,
		"write-through reached disk neither as FUA nor flush: %+v -> %+v", s1, s2)

	// 3. Clean unmount must flush the disk.
	v.Unmount()
	s3 := cache.Stats()
	if v.Encrypted() {
		c.Expect(s3.PendingAtoms == 0, "unflushed atoms left after closing encrypted volume: %+v", s3)
	} else {
		c.Logf("plain disk offlined: %d atom(s) remaining in disk volatile cache", s3.PendingAtoms)
	}
	c.Expect(s3.Flushes > s2.Flushes, "dismount did not flush the disk: %+v -> %+v", s2, s3)

	v.Unplug()
	v.HostCheck()
	v.Done()
}

func powerCutFS(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f5", Size: 4 * GiB, Cached: true})
	ackFile := c.Tool("f5_jack.txt")
	outFile := c.Tool("f5_jout.txt")
	c.PS(fmt.Sprintf(`Remove-Item %s -ErrorAction SilentlyContinue; New-Item -ItemType Directory %s | Out-Null`,
		ackFile, v.Path("j")), 0)

	seed := c.Seed + 4242
	pid := c.Spawn(fmt.Sprintf("%s journal %s %s %d 3600", c.Tool("fsx.exe"), v.Path("j"), ackFile, seed), outFile)
	time.Sleep(40 * time.Second)
	c.Expect(c.G.Alive(pid), "fsx journal stopped before power cut:\n%s", report.Tail(c.Text(outFile), 1500))

	res, err := c.VM.PowerCut([]*nbdcache.Server{v.Cache}, seed, 0.5, 15*time.Minute)
	c.Must(err, "power cut")
	c.Logf("power cut: %v", res)

	v.Rediscover()
	ackText := c.Text(ackFile)
	v.Mount()

	got := c.GuestTree(v.Path("j"))
	normalizedAck := strings.ReplaceAll(strings.ReplaceAll(ackText, "\r\n", "\n"), "\n", "\r\n")
	problems, nacked, err := pattern.JournalCheck(seed, normalizedAck, got, c.FS.Caps().SplitReplace)
	c.Must(err, "verifying fsx journal")
	c.Expect(nacked > 0, "no journal operation was acknowledged")
	c.Expect(len(problems) == 0, "%s lost acknowledged operations (%d acked): %v",
		c.FS.Windows(), nacked, problems[:min(10, len(problems))])

	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.Cache.Stop()
	v.HostCheck()
	c.Logf("power cut: %d acknowledged operations intact", nacked)
	v.Done()
}
