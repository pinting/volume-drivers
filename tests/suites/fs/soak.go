// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "S1",
		Name:  "soak",
		Run:   testSoak,
		Bench: true, // this takes a long time, so it's only run if selected with --only
		Title: "soak: SOAK_MINUTES=20 of daily use from four parallel jobs (robocopy of a 1,500-file tree, a 256 MiB " +
			"file copied in and out, small-file churn, appends with write-through flushes), every copy verified by hash; " +
			"chkdsk/fsck and the host reader at the end",
	})
}

//go:embed soak.ps1
var soakScript string

var soakResult = regexp.MustCompile(`SOAK (\w+) rounds=(\d+) errors=(\d+)`)

// testSoak keeps a volume busy like on a normal working day. It runs for minutes rather than
// seconds, unlike the other tests, and each job checks what it has written.
func testSoak(c *harness.Ctx) {
	minutes := harness.GetEnvInt("SOAK_MINUTES", 20)
	v := c.NewVolume(harness.VolumeSpec{ID: "s1", Size: 1536 * MiB, NVMe: true, Label: "SOAK"})
	script := fmt.Sprintf("$V = '%s:'; $Minutes = %d\n%s", v.Letter, minutes, soakScript)
	r := c.RunPS(script, time.Duration(minutes+30)*time.Minute)
	out := r.Stdout + r.Stderr

	c.Logf("soak output:\n%s", report.Tail(out, 4000))

	found := soakResult.FindAllStringSubmatch(out, -1)

	c.Expect(len(found) == 4, "soak: %d of the 4 jobs reported:\n%s", len(found), report.Tail(out, 3000))

	for _, m := range found {
		rounds, _ := strconv.Atoi(m[2])

		c.Expect(rounds > 0 && m[3] == "0",
			"soak job %s: %s rounds, %s errors:\n%s", m[1], m[2], m[3], report.Tail(out, 3000))
	}

	c.Expect(!strings.Contains(out, "Exception"), "soak: a job failed:\n%s", report.Tail(out, 3000))

	v.Finish()
}
