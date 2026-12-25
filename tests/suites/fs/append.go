// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F26",
		Name: "append",
		Run:  testAppend,
		Title: "eight writers append to one file, each through a handle of its own, as programs that share a log: cached, " +
			"write-through and unbuffered; no record is lost, torn or out of order",
	})
}

func testAppend(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f26", Size: 384 * MiB, NVMe: canUseNVMe(c)})

	for round := range 3 {
		for _, mode := range []struct {
			name    string
			records int
		}{
			{name: "cached", records: 4000},
			{name: "through", records: 300},
			{name: "direct", records: 500},
		} {
			command := fmt.Sprintf("%s append %s 8 %d %s", c.Tool("fsx.exe"), v.Path("log_"+mode.name+".bin"), mode.records, mode.name)
			out := c.RunPS(command, 10*time.Minute).Stdout

			c.Expect(strings.Contains(out, "APPEND_OK"), "F26 round %d, %s: %s", round, mode.name, out)
		}
	}

	v.Finish()
}
