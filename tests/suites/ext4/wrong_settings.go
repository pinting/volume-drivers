// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "E24",
		Name:    "wrong-settings",
		Run:     testWrongSettings,
		Reboots: true,
		Title: "a setting in the registry stored as text or binary data instead of a number, as somebody might do by mistake: Windows still starts, " +
			"the driver ignores it and uses the others",
	})
}

// Without a check of the type, Windows takes the default for the size of the driver's buffer if a value
// is binary. For the file mode this is 0644 or 420, so all of these 200 bytes would be written over the
// driver's stack while Windows starts.
const wrongSettingsScript = `
$k = 'HKLM:\SYSTEM\CurrentControlSet\Services\winext4\Parameters'
if (-not (Test-Path $k)) { New-Item $k | Out-Null }
Set-ItemProperty $k DefaultFileMode ([byte[]](1..200)) -Type Binary
Set-ItemProperty $k DefaultUid ('1234' * 200) -Type String
Set-ItemProperty $k DefaultGid 1234 -Type DWord`

func testWrongSettings(c *harness.Ctx) {
	c.MustRunPS(wrongSettingsScript, time.Minute)
	c.Must(c.VM.Reboot(), "rebooting")

	stats := c.RunPS(c.Tool("e4diag.exe")+" stats", time.Minute).Stdout

	c.Expect(strings.Contains(stats, "self_test_failures=0"), "E24: WinExt4 doesn't run after the restart:\n%s", stats)

	disk := attachDisk(c, "e24", "E24", makePartition(c, "e24", "", 64), harness.DiskOpts{})

	disk.mustRunPS(`[IO.File]::WriteAllText('{{l}}:\new.txt', 'x')`, time.Minute)

	shown := disk.readTree()

	disk.dismount()

	img := disk.extract()

	checkClean(c, img, "E24")

	tree := readHostTree(c, img, 512)

	checkTree(c, "E24 (host vs Windows)", tree, shown)

	entry := tree["new.txt"]

	c.Expect(entry != nil && entry.UID == 0 && entry.GID == 1234 && entry.Perm == 0o644,
		"E24: the new file is %+v on the host, expected owner 0:1234 and mode 644, as only the setting for the group is right", entry)
	disk.remove(img)
}
