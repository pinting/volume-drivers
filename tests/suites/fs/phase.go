// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "P13",
		Name:  "bench-phase",
		Run:   testBenchPhase,
		Title: "a phase of the small files alone (P13_PHASES), with a profile (P13_PROF)",
		Bench: true,
	})
}

func testBenchPhase(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "p13v", Size: benchDisk, NVMe: true, Label: "BENCH", Preallocate: true})
	_, plain := createPlainNTFS(c, nil)
	phases := strings.Fields(os.Getenv("P13_PHASES"))

	runBench(c, v.Letter+":", 1)

	round := func(letter string) {
		for _, phase := range phases {
			out := c.RunPS("& '"+c.Tool("fsbench.exe")+"' "+letter+": 1 "+phase, 5*time.Minute).Stdout
			c.Logf("P13 %s: %s", letter, strings.TrimSpace(out))
		}
	}

	for range 3 {
		round(plain)
		round(v.Letter)
	}

	if profile := os.Getenv("P13_PROF"); profile != "" {
		stop := startProfile(c, profile)

		for range 12 {
			round(v.Letter)
		}

		stop()
	}
}
