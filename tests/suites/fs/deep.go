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
		ID:   "F47",
		Name: "deep-folders",
		Run:  testDeep,
		Title: "a file in thousands of nested directories: opened by its ID right after mounting, by its path, the topmost directory " +
			"renamed, everything deleted; Btrfs also sends a snapshot of it",
	})
}

// testDeep would crash Windows if the driver called itself for every directory, as kernel stacks only
// have 24 KB.
func testDeep(c *harness.Ctx) {
	depth := 3000

	// The time grows with the square of this, as btrfs.exe opens every directory by its full path. Driver
	// Verifier makes that take over 20 minutes. This is still far more than would fit on the stack.
	if len(c.Profile.Verify) > 0 {
		depth = 1000
	}

	v := c.NewVolume(harness.VolumeSpec{ID: "f47", Size: 512 * MiB})
	first, second := v.Path("first"), v.Path("second")
	isBtrfs := c.FS.Name() == "btrfs"

	btrfs := func(arguments string) {
		start := time.Now()
		c.MustRunPS(fmt.Sprintf(`C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe %s 2>&1 | Out-String
if ($LASTEXITCODE) { throw "btrfs: $LASTEXITCODE" }`, arguments), 20*time.Minute)
		c.Logf("F47: btrfs %s: %.1f s", strings.Join(strings.Fields(arguments)[:2], " "), time.Since(start).Seconds())
	}

	run := func(command, folder, more string) string {
		start := time.Now()
		out := c.RunPS(fmt.Sprintf("%s %s '%s' %d %s 2>&1 | Out-String", c.Tool("deep.exe"), command, folder, depth, more), 10*time.Minute).Stdout

		c.Expect(strings.Contains(out, "ALL GOOD"), "F47: %s: %s", command, report.Tail(out, 1000))
		c.Logf("F47: %s: %.1f s", command, time.Since(start).Seconds())

		return out
	}

	if isBtrfs { // only subvolumes can be sent
		btrfs(fmt.Sprintf("subvolume create '%s'", first))
	}

	_, id, hasID := strings.Cut(run("make", first, ""), "ID ")

	v.Remount()

	if hasID && c.FS.Name() != "exfat" { // exFAT can't open files by ID
		run("id", first, strings.Fields(id)[0])
	}

	run("path", first, "")
	c.MustRunPS(fmt.Sprintf(`Rename-Item -LiteralPath '%s' -NewName second`, first), 5*time.Minute)
	run("path", second, "")
	v.Remount()
	run("path", second, "")

	if isBtrfs {
		one, two := v.Path("one"), v.Path("two")

		btrfs(fmt.Sprintf("subvolume snapshot -r '%s' '%s'", second, one))
		run("change", second, "")
		btrfs(fmt.Sprintf("subvolume snapshot -r '%s' '%s'", second, two))
		btrfs(fmt.Sprintf(`send -p '%s' -f C:\f47.send '%s'`, one, two))
		btrfs(fmt.Sprintf("subvolume delete '%s' '%s'", one, two))
	}

	run("delete", second, "")
	checkSettled(c, v)
}
