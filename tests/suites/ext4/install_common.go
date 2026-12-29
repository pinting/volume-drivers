// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

// lockUser is a standard user, as which E19 and E20 try to modify the installed directories.
const lockUser = "e19user"

//go:embed lock_probe.ps1
var lockProbeScript string

// runInstaller runs a batch file from the copied dist directories as administrator, like a user
// would.
func runInstaller(c *harness.Ctx, path string, args ...string) (int, string) {
	rc, out := c.Run(fmt.Sprintf(`cmd /c '"%s" %s 2>&1' | Out-String`, path, strings.Join(args, " ")), 10*time.Minute)

	c.Logf("%s %s: exit code %d\n%s", c.Test.ID, path, rc, report.Tail(out, 1500))

	return rc, out
}

// mustRunInstaller does the same and returns the output. The test fails if this isn't successful.
func mustRunInstaller(c *harness.Ctx, path string, args ...string) string {
	rc, out := runInstaller(c, path, args...)

	c.Expect(rc == 0, "%s: %s failed with exit code %d:\n%s", c.Test.ID, path, rc, report.Tail(out, 1500))

	return out
}

// checkInstallerRefuses runs a batch file that has to fail, with why in its output.
func checkInstallerRefuses(c *harness.Ctx, why, path string, args ...string) {
	rc, out := runInstaller(c, path, args...)

	c.Expect(rc != 0 && strings.Contains(out, why), "%s: %s %s: exit code %d, and %q expected:\n%s",
		c.Test.ID, path, strings.Join(args, " "), rc, why, out)
}

// checkMachine waits for a while for the state of the machine to be as expected, with one line per
// item. The Service Control Manager and the task scheduler can take some time.
func checkMachine(c *harness.Ctx, when, script string, want []string) {
	var got string

	ok := wait.Until(15*time.Second, time.Second, func() bool {
		got = strings.ReplaceAll(strings.TrimSpace(c.MustRunPS(script, 2*time.Minute)), "\r", "")

		return got == strings.Join(want, "\n")
	})

	c.Expect(ok, "%s %s: the machine's state is\n%s\nexpected\n%s", c.Test.ID, when, got, strings.Join(want, "\n"))
}

// createLockUser creates lockUser, replacing any existing one, and returns the password. The user
// is deleted at the end.
func createLockUser(c *harness.Ctx) string {
	password := fmt.Sprintf("E19-%d-x!", c.Seed)

	c.MustRunPS(harness.RenderPS(`Remove-LocalUser {{user}} -ErrorAction SilentlyContinue
$password = ConvertTo-SecureString '{{password}}' -AsPlainText -Force
New-LocalUser {{user}} -Password $password -AccountNeverExpires -PasswordNeverExpires | Out-Null`,
		map[string]string{"user": lockUser, "password": password}), time.Minute)

	c.Defer(func() { c.RunPS(`Remove-LocalUser `+lockUser+` -ErrorAction SilentlyContinue`, time.Minute) })

	return password
}

// probeFolder runs lock_probe.ps1 on a directory as lockUser. It returns "" if there's nothing
// wrong.
func probeFolder(c *harness.Ctx, password, dir, exe string) string {
	return strings.TrimSpace(c.MustRunPS(harness.RenderPS(lockProbeScript, map[string]string{
		"user":     lockUser,
		"password": password,
		"dir":      dir,
		"exe":      exe,
	}), 2*time.Minute))
}

// checkLocked checks that a standard user can't change anything in a directory that's run by
// elevated programs.
func checkLocked(c *harness.Ctx, when, password, dir, exe string) {
	out := probeFolder(c, password, dir, exe)

	c.Expect(out == "",
		"%s %s: a standard user can change what elevated programs run from %s:\n%s", c.Test.ID, when, dir, out)
}

// hasFileSystem waits for a while for a volume with this filesystem, and returns whether there is
// one.
func hasFileSystem(c *harness.Ctx, name string) bool {
	const script = `[IO.DriveInfo]::GetDrives() | Where-Object IsReady | ForEach-Object DriveFormat`

	return wait.Until(20*time.Second, time.Second, func() bool {
		return strings.Contains(c.RunPS(script, time.Minute).Stdout, name)
	})
}
