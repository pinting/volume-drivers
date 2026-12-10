// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F19",
		Name:  "fsx-parallel",
		Run:   fsxMany,
		Title: "fsx with many seeds (FSX_ROUNDS=4), three at a time on each of an NVMe and a USB volume, while files are copied to both",
	})
}

// fsxMany runs short fsx runs with a new seed each: F2 has one long one on an otherwise idle
// machine, which says little about bugs that depend on when the lazy writer gets to a page.
func fsxMany(c *harness.Ctx) {
	rounds := 4
	if s := os.Getenv("FSX_ROUNDS"); s != "" {
		rounds, _ = strconv.Atoi(s)
	}
	c.PushTree()
	vols := []*harness.Volume{
		c.NewVolume(harness.VolumeSpec{ID: "f19n", Size: 384 * MiB, NVMe: fsxOnNVMe(c)}),
		c.NewVolume(harness.VolumeSpec{ID: "f19u", Size: 384 * MiB}),
	}

	var bad []string
	runs := 0
	for round := 0; round < rounds; round++ {
		for _, v := range vols {
			c.CopyTree(v.Letter, fmt.Sprintf("tree%d", round%2))
		}
		type job struct{ out, what string }
		var jobs []job
		var pids []int
		for vi, v := range vols {
			for k := 0; k < 3; k++ {
				seed := c.Seed + uint64(round*100+vi*10+k)
				name := fmt.Sprintf("f19_%s_%d", v.Letter, k)
				out := c.Tool(name + ".txt")
				c.PS("Remove-Item "+out+" -ErrorAction SilentlyContinue", time.Minute)
				pids = append(pids, c.Spawn(fmt.Sprintf("%s fsx %s %d 3000 8388608 %s", c.Tool("fsx.exe"),
					v.Path(fmt.Sprintf("fsx%d.bin", k)), seed, c.Tool(name+".bin")), out))
				jobs = append(jobs, job{out, fmt.Sprintf("round %d, %s, seed %d", round, v.Spec.ID, seed)})
			}
		}
		c.WaitPIDs(pids, 30*time.Minute)
		for _, j := range jobs {
			runs++
			if text := c.Text(j.out); !strings.Contains(text, "FSX_OK") {
				bad = append(bad, j.what+": "+fsxVerdict(text)+"\n"+report.Tail(text, 1200))
				c.Logf("F19 %s: %s", j.what, fsxVerdict(text))
			}
		}
	}
	c.Logf("F19: %d of %d fsx runs failed", len(bad), runs)
	c.Expect(len(bad) == 0, "%d of %d fsx runs failed:\n%s", len(bad), runs, strings.Join(bad, "\n"))

	for _, v := range vols {
		c.ExpectChkdsk(v.Letter)
		v.Unmount()
		v.Unplug()
		v.HostCheck()
		v.Done()
	}
}
