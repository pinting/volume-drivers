// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:    "P15",
		Name:  "wear",
		Bench: true,
		Run:   testWear,
		Title: "how much is written to the disk for everyday work, against plain NTFS in the same VM (P15_ROUNDS=2): MiB, writes and " +
			"flushes for each; medians in <work>/wear_<fs>_<enc>.json",
	})
}

// wearKinds are the kinds of work that costs.exe knows, in an order in which each finds the files it needs.
var wearKinds = []struct {
	name  string
	count int
}{
	{"idle", 60},        // seconds
	{"sequential", 256}, // MiB
	{"scattered", 8000},
	{"log_lines", 60}, // seconds
	{"database", 300},
	{"small_files", 3000},
	{"renames", 3000},
	{"deletes", 3000},
}

type wearVolume struct {
	letter  string
	cache   *nbdcache.Server
	results map[string][]float64
}

func testWear(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "p15v", Size: benchDisk, NVMe: true, Cached: true, FUA: true, Preallocate: true})
	this := &wearVolume{letter: v.Letter, cache: v.Cache, results: map[string][]float64{}}
	plain := &wearVolume{results: map[string][]float64{}}
	plainImage, letter := createPlainNTFS(c, &plain.cache)

	plain.letter = letter

	for range harness.GetEnvInt("P15_ROUNDS", 2) {
		for _, kind := range wearKinds {
			for _, volume := range []*wearVolume{plain, this} {
				before := volume.cache.Stats()
				out := c.RunPS(fmt.Sprintf(`& '%s' wear %s:\wear %d %s`, c.Tool("costs.exe"), volume.letter, kind.count, kind.name), 10*time.Minute).Stdout

				c.Expect(strings.Contains(out, "COSTS_OK"), "P15: %s on %s: %s", kind.name, volume.letter, out)

				if kind.name != "idle" { // what's still in memory belongs to this work as well
					time.Sleep(5 * time.Second)
					c.Flush(volume.letter)
				}

				after := volume.cache.Stats()
				volume.results[kind.name+" MiB"] = append(volume.results[kind.name+" MiB"], float64(after.BytesWritten-before.BytesWritten)/(1<<20))
				volume.results[kind.name+" writes"] = append(volume.results[kind.name+" writes"], float64(after.Writes-before.Writes))
				volume.results[kind.name+" flushes"] = append(volume.results[kind.name+" flushes"], float64(after.Flushes-before.Flushes))
			}
		}
	}

	c.Logf("P15: idle: NTFS %v MiB, %s %v MiB", plain.results["idle MiB"], c.FS.Name(), this.results["idle MiB"])
	writeResults(c, "wear_"+c.FS.Name()+"_"+c.Enc.Name()+".json", compareRuns(c, plain.results, this.results))
	detachPlainNTFS(c, plainImage, letter)
	v.Unplug()
	v.LastCheck()
}
