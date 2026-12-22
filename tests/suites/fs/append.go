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
		Run:  sharedAppend,
		Title: "eight writers append to one file, each through a handle of its own, as programs that share a log: cached, " +
			"write-through and unbuffered; no record is lost, torn or out of order",
	})
}

func sharedAppend(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f26", Size: 384 * MiB, NVMe: fsxOnNVMe(c)})
	for round := 0; round < 3; round++ {
		for _, mode := range []struct {
			name    string
			records int
		}{{"cached", 4000}, {"through", 300}, {"direct", 500}} {
			out := c.PS(fmt.Sprintf("%s append %s 8 %d %s", c.Tool("fsx.exe"), v.Path("log_"+mode.name+".bin"), mode.records, mode.name), 10*time.Minute).Stdout
			c.Expect(strings.Contains(out, "APPEND_OK"), "F26 round %d, %s: %s", round, mode.name, out)
		}
	}
	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.HostCheck()
	v.Done()
}
