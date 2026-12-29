// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:        "F46",
		Name:      "forced-power-cut",
		Run:       testForcedCut,
		Needs:     hasJournal,
		NeedsWhat: "metadata journal",
		SkipOn: func(fileSystem string, _ bool) string {
			if fileSystem == "ntfs" {
				return "NTFS fails this now and then: for a write-through handle, neither a flush nor FUA gets to an NVMe disk"
			}

			return ""
		},
		Title: "power cuts while programs have each of their writes forced to an NVMe disk (flushes, write-through, without the cache): " +
			"every write that was acknowledged is there",
	})
}

func testForcedCut(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f46", Size: 512 * MiB, Cached: true, FUA: true, NVMe: true})
	tool, ack, out := c.Tool("forced.exe"), c.Tool("f46_ack.txt"), c.Tool("f46_out.txt")
	prepared := c.RunPS(fmt.Sprintf(`%s prepare %s %d`, tool, v.Path("w"), c.Seed), 5*time.Minute).Stdout

	c.Expect(strings.Contains(prepared, "ALL GOOD"), "F46: making the files: %s", prepared)
	c.Flush(v.Letter)
	c.Remove(ack)

	pid := c.Spawn(fmt.Sprintf(`%s run %s %d %s`, tool, v.Path("w"), c.Seed, ack), out)
	readAcked := func() string { return strings.Join(strings.Fields(c.ReadText(ack)), " ") }
	writing := wait.Until(time.Minute, time.Second, func() bool { return strings.Count(readAcked(), " ") == 3 })

	c.Expect(writing, "F46: nothing was written: %s", c.ReadText(out))

	random := rand.New(rand.NewPCG(c.Seed, 46))
	kept := []float64{0, 0.5, 0.9} // proportion of the disk's cache that gets written
	acked := make([]string, 12)
	path := func(cut int) string { return c.Path(fmt.Sprintf("f46_cut%d.img", cut)) }
	before := v.Cache.Stats()

	for i := range acked {
		time.Sleep(time.Duration(random.IntN(3000)) * time.Millisecond)

		acked[i] = readAcked()
		result, err := v.Cache.CopyAfterCut(path(i), random.Uint64(), kept[i%len(kept)])

		c.Must(err, "copying the disk")
		c.Logf("F46: cut %d: %v, acknowledged %s", i, result, acked[i])
	}

	after := v.Cache.Stats()

	c.Logf("F46: %d flushes and %d writes with FUA", after.Flushes-before.Flushes, after.FUAWrites-before.FUAWrites)
	c.Expect(c.Guest.Alive(pid), "F46: the program stopped: %s", report.Tail(c.ReadText(out), 1500))
	c.Guest.Kill(pid)
	v.Eject()

	v.Cache = nil // from now on use the image file directly
	var bad []string

	for i := range acked {
		c.Must(os.Rename(path(i), v.Image), "bringing back the copy")
		v.Insert()

		checked := strings.TrimSpace(c.RunPS(fmt.Sprintf(`%s check %s %d %s`, tool, v.Path("w"), c.Seed, acked[i]), 5*time.Minute).Stdout)

		c.Logf("F46: cut %d: %s", i, strings.ReplaceAll(checked, "\r\n", "; "))

		if !strings.Contains(checked, "ALL GOOD") {
			bad = append(bad, fmt.Sprintf("cut %d: %s", i, checked))
		}

		v.CheckOut()
	}

	c.Expect(len(bad) == 0, "F46: %s", strings.Join(bad, "\n"))
	v.Done()
}
