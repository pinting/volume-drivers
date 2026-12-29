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
		ID:        "F8",
		Name:      "acl",
		Run:       testACL,
		Needs:     hasACLs,
		NeedsWhat: "file ACLs",
		Title:     "file security: standard user can list root and write in allowed dir, cannot read denied file, and cannot open volume raw",
	})
}

func testACL(c *harness.Ctx) {
	user := c.CreateStandardUser()
	v := c.NewVolume(harness.VolumeSpec{ID: "f8", Size: 128 * MiB})
	letter := v.Letter

	setupACLs := harness.RenderPS(`
New-Item -ItemType Directory '{{l}}:\shared', '{{l}}:\private' | Out-Null
icacls '{{l}}:\shared' /grant 'Users:(OI)(CI)M' | Out-Null
icacls '{{l}}:\private' /inheritance:r /grant 'Administrators:(OI)(CI)F' 'SYSTEM:(OI)(CI)F' | Out-Null
Set-Content '{{l}}:\private\secret.txt' 'classified-4711'
`, map[string]string{"l": letter})

	c.MustRunPS(setupACLs, 5*time.Minute)

	runAsUser := func(script string) string {
		r, err := user.RunPS(script, 2*time.Minute)

		c.Must(err, "running PowerShell as standard user")

		return r.Stdout + r.Stderr
	}

	out := runAsUser(fmt.Sprintf(`Set-Content %[1]s:\shared\mine.txt 'user file'; Get-Content %[1]s:\shared\mine.txt`, letter))

	c.Expect(strings.Contains(out, "user file"), "standard user could not write/read allowed directory: %s", out)

	out = runAsUser(fmt.Sprintf(`Get-Content %s:\private\secret.txt -ErrorAction SilentlyContinue; 'DONE'`, letter))

	// look for the contents rather than for "secret", as this is part of the file's path and so could
	// be in an error message
	c.Expect(!strings.Contains(out, "classified-4711"),
		"standard user read ACL-denied file: %s", report.Tail(out, 1000))

	out = runAsUser(fmt.Sprintf(`Get-ChildItem %s:\ | Select-Object -ExpandProperty Name`, letter))

	c.Expect(strings.Contains(out, "shared"), "standard user could not list volume root: %s", out)

	out = c.TryOpen(user, `\\.\`+letter+":", "Read")

	// on this machine Windows allows the user to do this on its own NTFS, without any of our drivers
	if c.Enc.Name() == "none" && c.FS.Name() == "ntfs" {
		c.Logf("F8: a standard user opens Windows' own volume raw: %s", strings.TrimSpace(out))
	} else {
		c.Expect(strings.Contains(out, "DENIED"), "standard user opened volume raw: %s", out)
	}

	v.Eject()
	v.LastCheck()
}
