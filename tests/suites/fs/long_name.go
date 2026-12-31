// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F54",
		Name:  "longest-names",
		Run:   testLongestNames,
		Title: "names of 64 KiB, the most that a request can have, as files, folders and streams: all are refused, and nothing is left behind",
	})
}

//go:embed long_name.ps1
var longNameScript string

// a line with a status that means success
var acceptedNameRE = regexp.MustCompile(`(?m)^.*\.\.\..* 00000000.*$`)

func testLongestNames(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f54", Size: 256 * MiB})

	c.MustRunPS(fmt.Sprintf(`[void][IO.Directory]::CreateDirectory('%s')`, v.Path("place")), time.Minute)

	out := c.RunPS(fmt.Sprintf("& {\n%s\n} '%s' 2>&1 | Out-String -Width 300", longNameScript, v.Path("place")), 10*time.Minute).Stdout

	c.Logf("F54: %s", strings.TrimSpace(out))
	c.Expect(strings.Count(out, "...") == 21, "F54: the program failed:\n%s", out)
	c.Expect(!acceptedNameRE.MatchString(out), "F54: a name that is too long was accepted:\n%s", out)
	c.Expect(strings.Contains(out, "left: file folder\r\n"), "F54: something was left behind:\n%s", out)
	v.Eject()
	v.LastCheck()
}
