// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	_ "embed"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

func init() {
	register(harness.Test{
		ID:      "L16",
		Name:    "tray",
		Run:     testTray,
		Desktop: true,
		Reboots: true,
		Title: "the tray icon: it's there after logging on, comes back when Explorer restarts, appears if the program " +
			"started before the taskbar, and if it's started a second time",
	})
}

//go:embed tray.ps1
var trayScript string

const trayProgram = `C:\opt\volume-drivers\winluks\bin\winlukstray.exe`

func testTray(c *harness.Ctx) {
	c.MustRunPS(`Set-Content -Encoding UTF8 C:\wl\tray.ps1 `+vm.Quote(trayScript), time.Minute)

	c.Must(c.VM.Reboot(), "rebooting")
	checkTray(c, "after logging on")

	c.MustRunPS(`Stop-Process -Force -Name explorer`, time.Minute)
	time.Sleep(5 * time.Second)
	checkTray(c, "after Explorer has restarted")

	c.MustRunPS(withoutTaskbarScript, 2*time.Minute)
	checkTray(c, "after starting it without a taskbar")

	_, err := c.Guest.RunInteractive("start "+trayProgram, false, time.Minute)

	c.Must(err, "starting the tray program")
	checkTray(c, "after starting it twice")

	c.Must(c.VM.Reboot(), "rebooting")
	checkTray(c, "after logging on again")
}

// withoutTaskbarScript starts the tray program while Explorer isn't running, and Explorer after it. This
// happens after logging on if Explorer takes longer. Explorer runs without administrator rights as usual.
const withoutTaskbarScript = `$ErrorActionPreference = 'Stop'
$k = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
Set-ItemProperty $k AutoRestartShell 0 -Type DWord
Stop-Process -Force -Name winlukstray, explorer
Start-Sleep 2
Start-ScheduledTask WinLuksTray
Start-Sleep 5
if (Get-Process explorer -ErrorAction SilentlyContinue) { throw 'Explorer is still running' }
if (-not (Get-Process winlukstray -ErrorAction SilentlyContinue)) { throw 'the task has not started the tray program' }
Set-ItemProperty $k AutoRestartShell 1 -Type DWord
[void](Register-ScheduledTask -Force -TaskName shell -Action (New-ScheduledTaskAction -Execute explorer.exe) -Principal (New-ScheduledTaskPrincipal -GroupId S-1-5-32-545 -RunLevel Limited))
Start-ScheduledTask shell
Start-Sleep 5`

// checkTray waits for the icon to be on the taskbar.
func checkTray(c *harness.Ctx, when string) {
	rc, err := c.Guest.RunInteractive(`powershell -NoProfile -ExecutionPolicy Bypass -File C:\wl\tray.ps1`, true, 5*time.Minute)

	c.Must(err, "looking for the tray icon")

	state := c.RunPS(`Get-Process explorer, winlukstray -ErrorAction SilentlyContinue | Format-Table Name, Id, SessionId, StartTime | Out-String
Get-ScheduledTaskInfo WinLuksTray | Format-List LastRunTime, LastTaskResult | Out-String`, time.Minute).Stdout
	reason := map[int]string{0: "", 1: "it isn't running", 2: "it's running without an icon", 3: "it doesn't run as administrator"}[rc]

	c.Expect(rc == 0, "L16: the tray program %s: exit code %d, %s:\n%s", when, rc, reason, state)
	c.Logf("the tray icon is there %s", when)
}
