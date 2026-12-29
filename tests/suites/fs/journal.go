// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

// Journal is a program that changes files in its own directory, and records on the system disk what
// it was told is safe. After a power cut all of this has to be there.
type Journal struct {
	c        *harness.Ctx
	v        *harness.Volume
	dir      string
	seed     uint64
	pid      int
	ack, out string
}

// StartJournal starts one in dir, which is a new directory. If mode is "journal" it flushes each
// file with FlushFileBuffers, and if it's "through" it uses write-through handles instead.
func StartJournal(c *harness.Ctx, v *harness.Volume, mode, dir string, seed uint64) *Journal {
	j := &Journal{c: c, v: v, dir: dir, seed: seed,
		ack: c.Tool(fmt.Sprintf("%s_%s_ack.txt", v.Spec.ID, dir)), out: c.Tool(fmt.Sprintf("%s_%s_out.txt", v.Spec.ID, dir))}

	c.Remove(j.ack)
	c.MustRunPS(fmt.Sprintf(`New-Item -ItemType Directory %s | Out-Null`, v.Path(dir)), time.Minute)

	j.pid = c.Spawn(fmt.Sprintf("%s %s %s %s %d 3600", c.Tool("fsx.exe"), mode, v.Path(dir), j.ack, seed), j.out)

	return j
}

// ExpectRunning fails the test if the program has stopped. This should be called just before
// cutting the power.
func (j *Journal) ExpectRunning() {
	j.c.Expect(j.c.Guest.Alive(j.pid),
		"%s: fsx stopped before the power cut:\n%s", j.dir, report.Tail(j.c.ReadText(j.out), 1500))
}

// Check compares the directory with what the program was told, after the volume has been mounted
// again.
func (j *Journal) Check() {
	acks := strings.ReplaceAll(strings.ReplaceAll(j.c.ReadText(j.ack), "\r\n", "\n"), "\n", "\r\n")
	problems, n, err := pattern.CheckJournal(j.seed, acks, j.c.HashGuestTree(j.v.Path(j.dir)), j.c.FS.Caps().SplitReplace)

	j.c.Must(err, "%s: reading fsx's journal", j.dir)
	j.c.Expect(n > 0, "%s: no operation was acknowledged", j.dir)
	j.c.Expect(len(problems) == 0, "%s: %s lost acknowledged operations (%d acked): %v",
		j.dir, j.c.FS.Windows(), n, problems[:min(10, len(problems))])

	j.c.Logf("%s: %d acknowledged operations intact", j.dir, n)
}
