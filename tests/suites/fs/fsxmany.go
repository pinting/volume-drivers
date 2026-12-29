// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F19",
		Name:  "fsx-parallel",
		Run:   testFsxParallel,
		Title: "fsx with many seeds (FSX_ROUNDS=4), three at a time on each of an NVMe and a USB volume, while files are copied to both",
	})
}

// fsxRun is an fsx running in the background.
type fsxRun struct {
	what   string
	pid    int
	output string // file in the guest
}

// testFsxParallel runs lots of short fsx runs with different seeds. F2 is a single long run while
// nothing else is happening, which is unlikely to find bugs that depend on when the lazy writer
// gets to a page.
func testFsxParallel(c *harness.Ctx) {
	c.PushTree()

	volumes := []*harness.Volume{
		c.NewVolume(harness.VolumeSpec{ID: "f19n", Size: 384 * MiB, NVMe: canUseNVMe(c)}),
		c.NewVolume(harness.VolumeSpec{ID: "f19u", Size: 384 * MiB, NVMe: harness.GetEnvInt("FSX_NVME", 0) != 0}),
	}

	var bad []string
	total := 0

	for round := range harness.GetEnvInt("FSX_ROUNDS", 4) {
		for _, v := range volumes {
			c.CopyTree(v.Letter, fmt.Sprintf("tree%d", round%2))
		}

		var runs []fsxRun
		var pids []int

		for i, v := range volumes {
			for number := range 3 {
				run := startFsx(c, v, number, c.Seed+uint64(round*100+i*10+number))
				runs = append(runs, run)
				pids = append(pids, run.pid)
			}
		}

		c.WaitPIDs(pids, 30*time.Minute)
		if len(bad) > 0 && harness.GetEnvInt("FSX_STOP", 0) != 0 {
			break
		}

		c.Logf("F19: round %d finished, %d failed so far", round, len(bad))

		for _, run := range runs {
			total++

			if text := c.ReadText(run.output); !strings.Contains(text, "FSX_OK") {
				c.Logf("F19: round %d, %s: %s", round, run.what, FindVerdict(text))

				bad = append(bad, fmt.Sprintf("round %d, %s: %s\n%s", round, run.what, FindVerdict(text), report.Tail(text, 6000)))
			}
		}
	}

	c.Logf("F19: %d of %d fsx runs failed", len(bad), total)
	c.Expect(len(bad) == 0, "%d of %d fsx runs failed:\n%s", len(bad), total, strings.Join(bad, "\n"))

	for _, v := range volumes {
		v.Finish()
	}
}

func startFsx(c *harness.Ctx, v *harness.Volume, number int, seed uint64) fsxRun {
	name := fmt.Sprintf("f19_%s_%d", v.Letter, number)
	output := c.Tool(name + ".txt")
	operations, size := harness.GetEnvInt("FSX_OPS", 3000), harness.GetEnvInt("FSX_MB", 8)*MiB

	if number == 2 { // small files are stored differently, see RunSmallFsx
		operations, size = 20000, 12<<10
	}

	c.Remove(output)

	pid := c.Spawn(fmt.Sprintf("%s %s %d %d %d %s", getFsxCommand(c), v.Path(fmt.Sprintf("fsx%d.bin", number)),
		seed, operations, size, c.Tool(name+".bin")), output)

	return fsxRun{
		what:   fmt.Sprintf("%s, seed %d", v.Spec.ID, seed),
		pid:    pid,
		output: output,
	}
}
