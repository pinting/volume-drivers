// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F53",
		Name: "bare-names",
		Run:  testBareNames,
		SkipOn: func(fileSystem string, _ bool) string {
			if fileSystem == "exfat" {
				return "exFAT has no hard links"
			}

			return ""
		},
		Title: "requests for a hard link or a rename that only have the new name and no directory mean the file's own directory, " +
			"and renaming a file to another one of its names removes the old one",
	})
}

//go:embed bare_name.ps1
var bareNameScript string

func testBareNames(c *harness.Ctx) {
	const want = "link.txt 00000000 taken.txt C0000035 taken.txt 00000000 new.txt 00000000 link.txt 00000000 " +
		"link.txt=old taken.txt=old" // link.txt is the same file, so just the name new.txt goes away

	v := c.NewVolume(harness.VolumeSpec{ID: "f53", Size: 256 * MiB})

	c.MustRunPS(fmt.Sprintf(`[void][IO.Directory]::CreateDirectory('%s')`, v.Path("place")), time.Minute)

	out := c.RunPS(fmt.Sprintf("& {\n%s\n} '%s' 2>&1 | Out-String -Width 300", bareNameScript, v.Path("place")), 5*time.Minute).Stdout
	got := strings.Join(strings.Fields(out), " ")

	c.Expect(got == want, "F53: got:\n%s\nexpected:\n%s", got, want)
	v.Eject()
	v.LastCheck()
}
