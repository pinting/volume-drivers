// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "P2",
		Name: "bench-ab",
		Run:  benchAB,
		SkipOn: func(fileSystem string, encrypted bool) string {
			if fileSystem == "ntfs" && !encrypted {
				return "plain NTFS is the reference itself"
			}

			return ""
		},
		Bench: true,
		Title: "benchmark against plain NTFS in the same VM state: fsbench alternating between this volume and plain NTFS " +
			"on an identical 960 MiB NVMe disk (AB_ROUNDS=6 rounds, order swapped every round); medians and ratios in " +
			"<work>/bench_ab_<fs>_<enc>.json",
	})
}

// benchDisk is the size of the benchmarks' disks, which take all of it in memory: a file of 384 MiB is written over.
const benchDisk = 960 * MiB

// slowest is the part of plain NTFS' speed below which benchAB takes something for broken.
const slowest = 0.1

// benchAB compares a file system / encryption combination with plain NTFS, interleaving the
// runs: P1's columns are measured one after the other, and the buffered rows move with the
// guest's memory state between them by more than the drivers differ.
func benchAB(c *harness.Ctx) {
	rounds := harness.GetEnvInt("AB_ROUNDS", 6)
	v := c.NewVolume(harness.VolumeSpec{ID: "p2v", Size: benchDisk, NVMe: true, Label: "BENCH", Preallocate: true})
	img := c.Path("p2p.img")

	c.Must(image.CreateSparse(img, benchDisk), "plain image")
	c.Must(image.Preallocate(img), "preallocating the plain image")

	disk := c.Attach("p2p", img, harness.DiskOpts{NVMe: true, NoDiscard: true})
	pl := c.NextLetter()

	c.MustRunPS(fmt.Sprintf(`$ErrorActionPreference='Stop'; Initialize-Disk -Number %d -PartitionStyle GPT; New-Partition -DiskNumber %d -UseMaximumSize -DriveLetter %s | Format-Volume -FileSystem NTFS -NewFileSystemLabel PLAIN -Confirm:$false | Out-Null`, disk, disk, pl), 5*time.Minute)

	res := map[string]map[string][]float64{"plain": {}, "this": {}}

	for i := 0; i < rounds; i++ {
		order := []string{"plain", "this"}

		if i%2 == 1 {
			order = []string{"this", "plain"}
		}

		for _, which := range order {
			l := pl

			if which == "this" {
				l = v.Letter
			}

			for k, f := range benchRun(c, l+":", 1) {
				res[which][k] = append(res[which][k], f)
			}
		}
	}

	out := map[string]map[string]float64{}

	for _, k := range slices.Sorted(maps.Keys(res["plain"])) {
		p, t := median(res["plain"][k]), median(res["this"][k])

		if k == "runs" || p == 0 {
			continue
		}

		out[k] = map[string]float64{"plain_ntfs": p, "this": t, "ratio": t / p}

		c.Logf("%-13s plain NTFS %12.1f  %s@%s %12.1f  ratio %.2f  (runs: %v / %v)", k, p, c.FS.Name(), c.Enc.Name(), t, t/p,
			res["plain"][k], res["this"][k])

		// slower is one thing, unusable another: random writes on Btrfs once were at 0.03, getting slower with each
		c.Expect(t/p >= slowest, "%s is at %.3f of plain NTFS", k, t/p)
	}

	b, _ := json.MarshalIndent(out, "", "  ")
	path := filepath.Join(c.Env.Work, "bench_ab_"+c.FS.Name()+"_"+c.Enc.Name()+".json")

	c.Must(os.WriteFile(path, b, 0o644), "writing %s", path)
	c.Detach("p2p")
	c.DoneWith(img)
	v.Unplug()
	v.Done()
}

// median returns 0 if there are no numbers.
func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}

	s := slices.Sorted(slices.Values(xs))

	return (s[(len(s)-1)/2] + s[len(s)/2]) / 2
}
