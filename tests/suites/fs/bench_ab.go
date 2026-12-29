// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:   "P2",
		Name: "bench-ab",
		Run:  testBenchAB,
		SkipOn: func(fileSystem string, encrypted bool) string {
			if fileSystem == "ntfs" && !encrypted {
				return "plain NTFS is the reference itself"
			}

			return ""
		},
		Bench: true,
		Title: "benchmark against plain NTFS in the same VM state: fsbench alternating between this volume and plain NTFS " +
			"on an identical NVMe disk (AB_ROUNDS=6 rounds, order swapped every round); medians and ratios in " +
			"<work>/bench_ab_<fs>_<enc>.json",
	})
}

// benchDisk is the size of the disks for benchmarks, which are completely in memory. One of the
// benchmarks writes a file of 1 GiB, and another overwrites one of 384 MiB, for which Btrfs needs
// the space twice. If the disk is nearly full, it has to commit in between.
var benchDisk = int64(harness.GetEnvInt("BENCH_MIB", 3072)) * MiB

// slowest is the speed relative to plain NTFS below which testBenchAB assumes that something is
// broken.
const slowest = 0.1

// comparison contains the median of a metric for both filesystems.
type comparison struct {
	Plain float64 `json:"plain_ntfs"`
	This  float64 `json:"this"`
	Ratio float64 `json:"ratio"`
}

// testBenchAB compares a filesystem and encryption layer with plain NTFS, alternating between the
// two. P1 measures its columns one after another, and between them the state of the guest's memory
// changes the buffered results by more than the difference between the drivers.
func testBenchAB(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{
		ID:          "p2v",
		Size:        benchDisk,
		NVMe:        true,
		Label:       "BENCH",
		Preallocate: true,
	})

	plainImage, plainLetter := createPlainNTFS(c, nil)
	plain, this := map[string][]float64{}, map[string][]float64{}

	measure := func(letter string, into map[string][]float64) {
		for metric, value := range runBench(c, letter+":", 1) {
			into[metric] = append(into[metric], value)
		}
	}

	defer startProfile(c, os.Getenv("P2_PROF"))()

	for round := range harness.GetEnvInt("AB_ROUNDS", 6) {
		if round%2 == 0 {
			measure(plainLetter, plain)
			measure(v.Letter, this)
		} else {
			measure(v.Letter, this)
			measure(plainLetter, plain)
		}
	}

	results := compareRuns(c, plain, this)

	writeResults(c, "bench_ab_"+c.FS.Name()+"_"+c.Enc.Name()+".json", results)

	for metric, result := range results {
		// It's fine to be slower, but not to be unusable. Random writes on Btrfs were once at 0.03, and
		// got slower with each one.
		c.Expect(result.Ratio >= slowest, "%s is at %.3f of plain NTFS", metric, result.Ratio)
	}

	detachPlainNTFS(c, plainImage, plainLetter)
	v.Unplug()
	v.Done()
}

// createPlainNTFS creates the volume to compare with, and returns its image and drive letter. If
// cache isn't nil, this is set to the server of the disk, which counts what's written to it.
func createPlainNTFS(c *harness.Ctx, cache **nbdcache.Server) (string, string) {
	path := c.Path("p2p.img")

	c.Must(image.CreateSparse(path, benchDisk), "plain image")
	c.Must(image.Preallocate(path), "preallocating the plain image")

	opts := harness.DiskOpts{NVMe: true, NoDiscard: true}

	if cache != nil {
		*cache = c.CacheDisk("p2p", path, 512)
		opts.Cache, opts.FUA = *cache, true
	}

	letter := c.NextLetter()

	c.MustRunPS(harness.RenderPS(`$ErrorActionPreference = 'Stop'
Initialize-Disk -Number {{disk}} -PartitionStyle GPT
New-Partition -DiskNumber {{disk}} -UseMaximumSize -DriveLetter {{l}} |
    Format-Volume -FileSystem NTFS -NewFileSystemLabel PLAIN -Confirm:$false | Out-Null`, map[string]string{
		"disk": strconv.Itoa(c.Attach("p2p", path, opts)),
		"l":    letter,
	}), 5*time.Minute)

	return path, letter
}

// detachPlainNTFS dismounts the volume and removes its disk. Windows might refuse to remove an NVMe
// disk while the volume is mounted.
func detachPlainNTFS(c *harness.Ctx, path, letter string) {
	c.MustRunPS(fmt.Sprintf("Get-Partition -DriveLetter %s | Get-Disk | Set-Disk -IsOffline $true", letter), 5*time.Minute)
	c.Detach("p2p")
	c.DoneWith(path)
}

func compareRuns(c *harness.Ctx, plain, this map[string][]float64) map[string]comparison {
	results := map[string]comparison{}

	for _, metric := range slices.Sorted(maps.Keys(plain)) {
		result := comparison{Plain: getMedian(plain[metric]), This: getMedian(this[metric])}

		if metric == "runs" || result.Plain == 0 {
			continue
		}

		result.Ratio = result.This / result.Plain
		results[metric] = result

		c.Logf("%-13s plain NTFS %12.1f  %s@%s %12.1f  ratio %.2f  (runs: %v / %v)", metric, result.Plain,
			c.FS.Name(), c.Enc.Name(), result.This, result.Ratio, plain[metric], this[metric])
	}

	return results
}

// getMedian returns the median, or 0 if there are no numbers.
func getMedian(numbers []float64) float64 {
	if len(numbers) == 0 {
		return 0
	}

	sorted := slices.Sorted(slices.Values(numbers))

	return (sorted[(len(sorted)-1)/2] + sorted[len(sorted)/2]) / 2
}
