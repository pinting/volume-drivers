// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:        "F40",
		Name:      "sqlite-power-cut",
		Run:       databaseCut,
		Needs:     journaled,
		NeedsWhat: "metadata journal",
		Title: "power cuts under SQLite databases (Windows' own winsqlite3.dll) in WAL, truncate and delete mode: each is sound afterwards, " +
			"and has every transaction that its program was told is committed",
	})
}

// databaseCut: Windows goes on while the disk is copied as a power cut would have left it, again and again.
func databaseCut(c *harness.Ctx) {
	const cuts = 10
	tool := c.Tool("shared.exe")
	v := c.NewVolume(harness.VolumeSpec{ID: "f40", Size: 256 * MiB, Cached: true})

	modes := []string{"wal", "truncate", "delete"}
	type program struct {
		pid      int
		ack, out string
	}
	programs := make([]program, len(modes))
	told := func(p program) int { n, _ := strconv.Atoi(strings.TrimSpace(c.Text(p.ack))); return n }
	for i, mode := range modes {
		p := program{ack: c.Tool("f40_" + mode + "_ack.txt"), out: c.Tool("f40_" + mode + "_out.txt")}
		c.PS("Remove-Item "+p.ack+" -ErrorAction SilentlyContinue", time.Minute)
		p.pid = c.Spawn(fmt.Sprintf("%s sqlite-ack %s %s %s", tool, v.Path(mode+".db"), mode, p.ack), p.out)
		programs[i] = p
	}
	for i, p := range programs {
		c.Expect(wait.Until(time.Minute, time.Second, func() bool { return told(p) > 0 }), "F40: %s: nothing committed: %s", modes[i], c.Text(p.out))
	}

	r := rand.New(rand.NewPCG(c.Seed, 40))
	var copies [cuts]string
	var least [cuts][]int
	for i := range copies {
		time.Sleep(time.Duration(r.IntN(3000)) * time.Millisecond)
		for _, p := range programs {
			least[i] = append(least[i], told(p))
		}
		copies[i] = c.Path(fmt.Sprintf("f40_cut%d.img", i))
		res, err := v.Cache.CutCopy(copies[i], r.Uint64(), []float64{0, 0.5, 0.9}[i%3])
		c.Must(err, "copying the disk")
		c.Logf("F40: cut %d: %v, told %v", i, res, least[i])
	}
	for i, p := range programs {
		c.Expect(c.G.Alive(p.pid), "F40: %s: the program stopped: %s", modes[i], report.Tail(c.Text(p.out), 1500))
		c.G.Kill(p.pid)
	}
	v.Unmount()
	v.Unplug()

	v.Cache = nil // from here on the disk is the image file
	var bad []string
	for i := range copies {
		c.Must(os.Rename(copies[i], v.Image), "bringing back the copy")
		v.Plug()
		v.Mount()
		for m, mode := range modes {
			n := least[i][m]
			if mode == "delete" {
				// the commit is the journal's deletion, which SQLite doesn't flush on Windows: the last one can be undone
				n--
			}
			out := strings.TrimSpace(c.PS(fmt.Sprintf("%s sqlite-check %s %d 2>&1 | Out-String", tool, v.Path(mode+".db"), n), 5*time.Minute).Stdout)
			c.Logf("F40: cut %d: %s: %s", i, mode, out)
			if !strings.Contains(out, "SQLITE_OK") {
				bad = append(bad, fmt.Sprintf("cut %d, %s: %s", i, mode, out))
			}
		}
		c.ExpectChkdsk(v.Letter)
		v.Unmount()
		v.Unplug()
		v.HostCheck()
	}
	c.Expect(len(bad) == 0, "F40: %s", strings.Join(bad, "\n"))
	v.Done()
}
