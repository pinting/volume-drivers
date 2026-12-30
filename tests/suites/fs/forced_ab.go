// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:    "P14",
		Name:  "forced-ab",
		Bench: true,
		Run:   testForcedAB,
		Title: "forced writes against plain NTFS in the same VM state (P14_ROUNDS=7): time, flushes and writes to the disk " +
			"for each; medians in <work>/forced_ab_<fs>_<enc>.json. P14_FLUSH_US makes the disk take this long for a flush, like a real SSD, and P14_KINDS=a,b only does these",
	})
}

// forcedKinds are the ways of forcing writes that costs.exe knows, and how often it does each of
// them in a round.
var forcedKinds = []struct {
	name  string
	count int
}{
	{"flush_4k", 400},
	{"through_4k", 400},
	{"uncached_4k", 400},
	{"flush_64k", 200},
	{"flush_1m", 50},
	{"append_4k", 400},
	{"create_4k", 200},
	{"replace_4k", 200},
	{"own_files_4k", 1600}, // eight threads with a file each
	{"same_file_4k", 1600}, // eight threads with the same file
	{"read_beside", 1000},  // uncached reads while another file has writes forced
	{"write_beside", 1000},
	{"ring_4k", 400}, // through an I/O ring, not forced, to compare with the next two
	{"ring_flush_4k", 400},
	{"ring_through_4k", 400}, // write-through for each write rather than for the handle
}

var forcedTime = regexp.MustCompile(`RESULT us=([0-9.]+)`)

// forcedVolume is one of the two volumes, with the results of each round by kind and number.
type forcedVolume struct {
	letter  string
	cache   *nbdcache.Server
	results map[string][]float64
}

func (v *forcedVolume) add(name string, value float64) {
	v.results[name] = append(v.results[name], value)
}

func (v *forcedVolume) measure(c *harness.Ctx, kind string, count int) {
	before := v.cache.Stats()
	out := c.RunPS(fmt.Sprintf(`& '%s' forced %s:\forced %d %s`, c.Tool("costs.exe"), v.letter, count, kind), 10*time.Minute).Stdout

	// What the filesystem still has to write for these belongs to them as well.
	c.Flush(v.letter)

	after := v.cache.Stats()
	found := forcedTime.FindStringSubmatch(out)

	c.Expect(found != nil && strings.Contains(out, "COSTS_OK"), "P14: %s on %s: %s", kind, v.letter, out)

	took, err := strconv.ParseFloat(found[1], 64)

	c.Must(err, "the time of %s", kind)

	v.add(kind+" us", took)
	v.add(kind+" KiB", float64(after.BytesWritten-before.BytesWritten)/1024/float64(count))
	// a write with FUA makes the disk wait like a flush does
	v.add(kind+" flushes", float64(after.Flushes+after.FUAWrites-before.Flushes-before.FUAWrites)/float64(count))
}

func testForcedAB(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "p14v", Size: benchDisk, NVMe: true, Cached: true, FUA: true, Preallocate: true})
	this := &forcedVolume{letter: v.Letter, cache: v.Cache, results: map[string][]float64{}}
	plain := &forcedVolume{results: map[string][]float64{}}
	plainImage, letter := createPlainNTFS(c, &plain.cache)

	plain.letter = letter

	for _, volume := range []*forcedVolume{plain, this} {
		c.MustRunPS(fmt.Sprintf(`& '%s' prepare-forced %s:\forced`, c.Tool("costs.exe"), volume.letter), 5*time.Minute)
		c.Flush(volume.letter)
	}

	flushTime := time.Duration(harness.GetEnvInt("P14_FLUSH_US", 0)) * time.Microsecond

	this.cache.SetFlushTime(flushTime)
	plain.cache.SetFlushTime(flushTime)

	for round := range harness.GetEnvInt("P14_ROUNDS", 7) {
		order := []*forcedVolume{plain, this}

		if round%2 == 1 {
			order = []*forcedVolume{this, plain}
		}

		for _, kind := range forcedKinds {
			if only := os.Getenv("P14_KINDS"); only != "" && !strings.Contains(only, kind.name) {
				continue
			}

			for _, volume := range order {
				volume.measure(c, kind.name, kind.count)
			}
		}
	}

	writeResults(c, "forced_ab_"+c.FS.Name()+"_"+c.Enc.Name()+".json", compareRuns(c, plain.results, this.results))

	detachPlainNTFS(c, plainImage, letter)
	v.Unplug()
	v.LastCheck()
}
