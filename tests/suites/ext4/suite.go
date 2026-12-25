// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package ext4 contains WinExt4-specific integration tests (E1–E23) that exercise ext4
// on-disk features, partition layouts, xattrs, journaling, orphans, corruption resilience,
// and low-resources stress directly on plain disks.
package ext4

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

// register registers an ext4-specific integration test (runs on ext4@none).
func register(t harness.Test) {
	t.OnlyFS = "ext4"
	t.OnlyEnc = "none"

	harness.Register(t)
}

// runTool runs a command of e4test.exe, which has to exit with 0 and print ok.
func runTool(c *harness.Ctx, ok, args string, timeout time.Duration) string {
	rc, out := c.Run(fmt.Sprintf(`cmd /c "%s %s 2>&1"`, c.Tool("e4test.exe"), args), timeout)

	c.Expect(rc == 0 && strings.Contains(out, ok),
		"e4test %s failed (%d; %s expected):\n%s", args, rc, ok, report.Tail(out, 3000))

	return out
}
