// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B39",
		Name: "btrfs-new-files",
		Run:  testNewFiles,
		Title: "power cuts while a program makes, writes, renames and deletes files, and has some of them forced to the disk: all that was " +
			"done before the last forced write that was acknowledged is there, and the folder is as it was at one moment",
	})
}

func testNewFiles(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b39", Size: 1024 * mib, Cached: true, FUA: true, NVMe: c.Seed%2 == 1})

	tool, ack, out := c.Tool("newfiles.exe"), c.Tool("b39_ack.txt"), c.Tool("b39_out.txt")
	folder := v.Path("n")

	c.Remove(ack)

	pid := c.Spawn(fmt.Sprintf(`%s run %s %d %s`, tool, folder, c.Seed, ack), out)
	acknowledged := func() string { return strings.TrimSpace(c.ReadText(ack)) }

	c.Expect(wait.Until(time.Minute, time.Second, func() bool { return acknowledged() != "" }), "B39: nothing was written: %s", c.ReadText(out))

	random := rand.New(rand.NewPCG(c.Seed, 39))
	kept := []float64{0, 0.5, 0.9}
	cuts := make([]forcedCut, harness.GetEnvInt("B39_CUTS", 16))
	began, before := time.Now(), v.Cache.Stats()

	for i := range cuts {
		time.Sleep(time.Duration(random.IntN(3000)) * time.Millisecond)

		cut := &cuts[i]
		cut.path = c.Path(fmt.Sprintf("b39_cut%d.img", i))
		cut.acked = acknowledged()

		result, err := v.Cache.CopyAfterCut(cut.path, random.Uint64(), kept[i%len(kept)])

		c.Must(err, "copying the disk")
		c.Logf("B39: cut %d: %v, acknowledged %s", i, result, cut.acked)
	}

	after := v.Cache.Stats()
	c.Logf("B39: %.0f s, %s steps, %d MiB written, %d flushes", time.Since(began).Seconds(), acknowledged(),
		(after.BytesWritten-before.BytesWritten)>>20, after.Flushes-before.Flushes)
	c.Expect(c.Guest.Alive(pid), "B39: the program stopped: %s", report.Tail(c.ReadText(out), 1500))
	c.Guest.Kill(pid)
	v.Eject()

	v.Cache = nil // from now on use the image file directly
	var bad []string
	logs := 0

	for i, cut := range cuts {
		c.Must(os.Rename(cut.path, v.Image), "bringing back the copy")

		if hasLog(c, v) {
			cut.log = true
			logs++
		}

		// keep the file system as it was after the power cut, for a look at it on Linux
		if keep := os.Getenv("B39_KEEP"); keep != "" {
			name := filepath.Join(keep, fmt.Sprintf("cut%d", i))

			c.Must(os.Rename(v.ExtractImage(), name+".img"), "keeping the copy")
			c.Must(os.WriteFile(name+".acked", []byte(fmt.Sprintf("%d %s", c.Seed, cut.acked)), 0o644), "keeping the step")
		}

		v.Insert()

		checked := strings.TrimSpace(c.RunPS(fmt.Sprintf(`%s check %s %d %s 2>&1 | Out-String; try { [IO.File]::WriteAllText('%s', 'x'); 'WRITABLE' } catch { "$_" }`,
			tool, folder, c.Seed, cut.acked, v.Path("new.txt")), 5*time.Minute).Stdout)

		c.Logf("B39: cut %d (log: %v): %s", i, cut.log, strings.ReplaceAll(checked, "\r\n", "; "))

		if !strings.Contains(checked, "ALL GOOD") || !strings.Contains(checked, "WRITABLE") {
			bad = append(bad, fmt.Sprintf("cut %d (log: %v): %s", i, cut.log, checked))
		}

		v.CheckOut()
	}

	c.Expect(len(bad) == 0, "B39: %s", strings.Join(bad, "\n"))
	c.Expect(logs > 0, "B39: no cut has a log")
	v.Done()
}
