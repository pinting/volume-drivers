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

// lockUser is the standard user E19 and E20 try the installed folders as.
const lockUser = "e19user"

//go:embed lock_probe.ps1
var lockProbeScript string

// runInstaller runs a batch file from the pushed dist folders as administrator, as a user would.
func runInstaller(c *harness.Ctx, path string, args ...string) (int, string) {
	rc, out := c.Run(fmt.Sprintf(`cmd /c '"%s" %s 2>&1' | Out-String`, path, strings.Join(args, " ")), 10*time.Minute)

	c.Logf("%s %s: exit code %d\n%s", c.Test.ID, path, rc, report.Tail(out, 1500))

	return rc, out
}

// mustRunInstaller runs one that has to succeed, and returns what it printed.
func mustRunInstaller(c *harness.Ctx, path string, args ...string) string {
	rc, out := runInstaller(c, path, args...)

	c.Expect(rc == 0, "%s: %s failed with exit code %d:\n%s", c.Test.ID, path, rc, report.Tail(out, 1500))

	return out
}

// checkInstallerRefuses runs one that has to fail, and say why.
func checkInstallerRefuses(c *harness.Ctx, why, path string, args ...string) {
	rc, out := runInstaller(c, path, args...)

	c.Expect(rc != 0 && strings.Contains(out, why), "%s: %s %s: exit code %d, and %q expected:\n%s",
		c.Test.ID, path, strings.Join(args, " "), rc, why, out)
}

// checkMachine waits a little for the machine's state (the Service Control Manager and the task
// scheduler take their time) to be what it has to be: a line for each item.
func checkMachine(c *harness.Ctx, when, script string, want []string) {
	var got string

	ok := wait.Until(15*time.Second, time.Second, func() bool {
		got = strings.ReplaceAll(strings.TrimSpace(c.MustRunPS(script, 2*time.Minute)), "\r", "")

		return got == strings.Join(want, "\n")
	})

	c.Expect(ok, "%s %s: the machine's state is\n%s\nexpected\n%s", c.Test.ID, when, got, strings.Join(want, "\n"))
}

// createLockUser creates lockUser (again) and returns its password; it is removed at the end.
func createLockUser(c *harness.Ctx) string {
	password := fmt.Sprintf("E19-%d-x!", c.Seed)

	c.MustRunPS(harness.RenderPS(`Remove-LocalUser {{user}} -ErrorAction SilentlyContinue
$password = ConvertTo-SecureString '{{password}}' -AsPlainText -Force
New-LocalUser {{user}} -Password $password -AccountNeverExpires -PasswordNeverExpires | Out-Null`,
		map[string]string{"user": lockUser, "password": password}), time.Minute)

	c.Defer(func() { c.RunPS(`Remove-LocalUser `+lockUser+` -ErrorAction SilentlyContinue`, time.Minute) })

	return password
}

// probeFolder tries, as lockUser (a standard user), what lock_probe.ps1 says. It returns nothing if the folder is as it
// should be.
func probeFolder(c *harness.Ctx, password, dir, exe string) string {
	return strings.TrimSpace(c.MustRunPS(harness.RenderPS(lockProbeScript, map[string]string{
		"user":     lockUser,
		"password": password,
		"dir":      dir,
		"exe":      exe,
	}), 2*time.Minute))
}

// checkLocked checks that a standard user can't change what elevated programs run from a folder.
func checkLocked(c *harness.Ctx, when, password, dir, exe string) {
	out := probeFolder(c, password, dir, exe)

	c.Expect(out == "",
		"%s %s: a standard user can change what elevated programs run from %s:\n%s", c.Test.ID, when, dir, out)
}

// hasFileSystem waits a while for a volume with a file system to be there, and says whether one is.
func hasFileSystem(c *harness.Ctx, name string) bool {
	const script = `[IO.DriveInfo]::GetDrives() | Where-Object IsReady | ForEach-Object DriveFormat`

	return wait.Until(20*time.Second, time.Second, func() bool {
		return strings.Contains(c.RunPS(script, time.Minute).Stdout, name)
	})
}
