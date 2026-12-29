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
		Run:       testDatabaseCut,
		Needs:     hasJournal,
		NeedsWhat: "metadata journal",
		Title: "power cuts under SQLite databases (Windows' own winsqlite3.dll) in WAL, truncate and delete mode: each is sound afterwards, " +
			"and has every transaction that its program was told is committed",
	})
}

// databaseProgram is a program that commits transactions to a database, and records on the system
// disk how many there have been.
type databaseProgram struct {
	c        *harness.Ctx
	mode     string // journal mode of SQLite
	database string
	pid      int
	log      string // path in the guest, as for the other files
	output   string
}

func startDatabase(c *harness.Ctx, v *harness.Volume, mode string) *databaseProgram {
	p := &databaseProgram{
		c:        c,
		mode:     mode,
		database: v.Path(mode + ".db"),
		log:      c.Tool("f40_" + mode + "_ack.txt"),
		output:   c.Tool("f40_" + mode + "_out.txt"),
	}

	c.Remove(p.log)

	p.pid = c.Spawn(fmt.Sprintf("%s sqlite-ack %s %s %s", c.Tool("shared.exe"), p.database, mode, p.log), p.output)

	return p
}

// readCommitted returns how many transactions have been committed according to SQLite.
func (p *databaseProgram) readCommitted() int {
	count, _ := strconv.Atoi(strings.TrimSpace(p.c.ReadText(p.log)))

	return count
}

func (p *databaseProgram) stop() {
	p.c.Expect(p.c.Guest.Alive(p.pid),
		"F40: %s: the program stopped: %s", p.mode, report.Tail(p.c.ReadText(p.output), 1500))

	p.c.Guest.Kill(p.pid)
}

// check returns what's wrong with the database, which has to contain at least this number of
// transactions.
func (p *databaseProgram) check(committed int) string {
	if p.mode == "delete" {
		// In this mode a transaction is committed by deleting the journal, which SQLite doesn't flush on
		// Windows. So the last one can be lost.
		committed--
	}

	command := fmt.Sprintf("%s sqlite-check %s %d 2>&1 | Out-String", p.c.Tool("shared.exe"), p.database, committed)
	out := strings.TrimSpace(p.c.RunPS(command, 5*time.Minute).Stdout)

	p.c.Logf("F40: %s: %s", p.mode, out)

	if strings.Contains(out, "SQLITE_OK") {
		return ""
	}

	return p.mode + ": " + out
}

// diskCopy is the state in which a power cut would have left the disk.
type diskCopy struct {
	path      string
	committed []int // number of transactions committed before this, for each program
}

// testDatabaseCut repeatedly copies the disk in the state that a power cut would have left it in,
// while Windows carries on.
func testDatabaseCut(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f40", Size: 256 * MiB, Cached: true})
	var programs []*databaseProgram

	for _, mode := range []string{"wal", "truncate", "delete"} {
		programs = append(programs, startDatabase(c, v, mode))
	}

	for _, p := range programs {
		committing := wait.Until(time.Minute, time.Second, func() bool { return p.readCommitted() > 0 })

		c.Expect(committing, "F40: %s: nothing committed: %s", p.mode, c.ReadText(p.output))
	}

	copies := copyDisks(c, v, programs)

	for _, p := range programs {
		p.stop()
	}

	v.Eject()

	v.Cache = nil // from now on use the image file directly
	var bad []string

	for i, copied := range copies {
		c.Must(os.Rename(copied.path, v.Image), "bringing back the copy")
		v.Insert()

		for j, p := range programs {
			if problem := p.check(copied.committed[j]); problem != "" {
				bad = append(bad, fmt.Sprintf("cut %d, %s", i, problem))
			}
		}

		v.CheckOut()
	}

	c.Expect(len(bad) == 0, "F40: %s", strings.Join(bad, "\n"))
	v.Done()
}

func copyDisks(c *harness.Ctx, v *harness.Volume, programs []*databaseProgram) []diskCopy {
	const cuts = 10

	random := rand.New(rand.NewPCG(c.Seed, 40))
	kept := []float64{0, 0.5, 0.9} // proportion of the disk's cache that gets written
	copies := make([]diskCopy, cuts)

	for i := range copies {
		time.Sleep(time.Duration(random.IntN(3000)) * time.Millisecond)

		copied := &copies[i]
		copied.path = c.Path(fmt.Sprintf("f40_cut%d.img", i))

		for _, p := range programs {
			copied.committed = append(copied.committed, p.readCommitted())
		}

		result, err := v.Cache.CopyAfterCut(copied.path, random.Uint64(), kept[i%len(kept)])

		c.Must(err, "copying the disk")
		c.Logf("F40: cut %d: %v, committed %v", i, result, copied.committed)
	}

	return copies
}
