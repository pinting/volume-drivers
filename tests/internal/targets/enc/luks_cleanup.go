// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package enc

import (
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// imageLoaded prints LOADED if winluks.sys is still loaded 20 s after the driver was stopped, or
// otherwise the time that it took (UNLOADED <s>). The image stays after STOPPED until the last
// reference to the deleted device objects is gone. After closing an NTFS volume this takes a few
// seconds, as the filesystem's stream files get closed lazily. After mounting with WinExt4 it
// stayed until the next boot, and was still there after several minutes.
const imageLoaded = `
Add-Type -TypeDefinition @"
using System; using System.Text; using System.Runtime.InteropServices;
public static class WlDrv {
  [DllImport("psapi.dll")] public static extern bool EnumDeviceDrivers([Out] IntPtr[] a, int cb, out int needed);
  [DllImport("psapi.dll", CharSet=CharSet.Unicode)] public static extern int GetDeviceDriverBaseNameW(IntPtr b, StringBuilder s, int n);
}
"@
function Mapped {
  $a = New-Object IntPtr[] 2048; $n = 0
  [WlDrv]::EnumDeviceDrivers($a, 8 * $a.Length, [ref]$n) | Out-Null
  for ($i = 0; $i -lt $n / 8; $i++) {
    $sb = New-Object Text.StringBuilder 260
    [WlDrv]::GetDeviceDriverBaseNameW($a[$i], $sb, 260) | Out-Null
    if ($sb.ToString() -ieq "winluks.sys") { return $true }
  }
  return $false
}
$t0 = Get-Date
while (Mapped) {
  if (((Get-Date) - $t0).TotalSeconds -ge 20) { "LOADED"; return }
  Start-Sleep -Milliseconds 100
}
"UNLOADED {0:N0}" -f ((Get-Date) - $t0).TotalSeconds
`

func (LUKS) Cleanup(g *vm.Guest) Left {
	var left Left

	if _, _, err := g.Winluks("close --all --force", vm.WinluksOpts{Timeout: 5 * time.Minute}); err != nil {
		left.Problems = append(left.Problems, "winluks close --all failed: "+err.Error())
	}

	_, log, err := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute})

	if err != nil {
		left.Problems = append(left.Problems, "reading WinLUKS's log: "+err.Error())
	}

	left.Log = "--- winluks ---\n" + log

	for _, line := range strings.Split(log, "\n") {
		if luksLogProblems.MatchString(line) {
			left.Problems = append(left.Problems, "WinLUKS driver log: "+strings.TrimSpace(line))
		}
	}

	stuck, known := unload(g)
	left.Known = known

	if stuck != "" {
		left.Problems = append(left.Problems, stuck, analyzeHolders(g))
	}

	return left
}

// analyzeHolders crashes Windows, as a dump might show who is holding the device. This could be a
// volume of the filter manager, or a thread that's still in a driver. There's nothing else left to
// do in this Windows anyway.
func analyzeHolders(g *vm.Guest) string {
	// only the end is kept, so put the most useful output last
	analysis, err := g.CrashDump("!stacks 2 btrfs", "!stacks 2 winext4", "!stacks 2 winluks", "!fltkd.volumes",
		`!drvobj \Driver\winluks 1`)

	if err != nil {
		return "no dump: " + err.Error()
	}

	return report.Tail(analysis, 12000)
}

// waitStopped waits until the driver has stopped and prints its state.
const waitStopped = `
for ($i = 0; $i -lt 60; $i++) {
    $state = (sc.exe query winluks | Select-String STATE)
    if ($state -match 'STOPPED') { break }
    Start-Sleep -Milliseconds 250
}
"DRIVER_STATE: $state"
`

// unload stops the driver, which has no open volumes. It returns why the driver can't be stopped or
// unloaded, or a known problem of Windows, see rawOnlyLinger and ntfsLinger.
func unload(g *vm.Guest) (string, string) {
	state := stopDriver(g)

	if !strings.Contains(state, "STOPPED") {
		if ntfs := listVolumes(g, "NTFS"); ntfs != "" {
			return "", ntfsLinger + ": " + ntfs
		}

		return "idle WinLUKS driver did not unload (leaked device object?): " + strings.TrimSpace(state) +
			"\nwhat holds it:\n" + listHolders(g), ""
	}

	image := strings.TrimSpace(g.ReadOutput(imageLoaded, 3*time.Minute))

	if seconds, gone := strings.CutPrefix(image, "UNLOADED "); gone {
		if seconds != "0" {
			report.Logf("WinLUKS's image unloaded %s s after the driver stopped", seconds)
		}

		return "", ""
	}

	// If the state is STOPPED but the image is still loaded, DriverUnload has been called but there's
	// still a reference to the device object of a deleted volume. Until this is gone the driver can't
	// be loaded again ("can't open the driver", error 2). This is a leaked reference, unless it's only
	// held by RAW volumes. WinExt4 used to leak the one that the I/O manager takes for each mount.
	if raw := listVolumes(g, "RAW"); raw != "" {
		return "", rawOnlyLinger + ": " + raw
	}

	return "WinLUKS is stopped but its image stayed loaded for 20 s: a closed volume's device object is still referenced", ""
}

func stopDriver(g *vm.Guest) string {
	state := g.ReadOutput("sc.exe stop winluks | Out-Null\n"+waitStopped, 2*time.Minute)

	if strings.Contains(state, "STOPPED") {
		return state
	}

	// Pages of a closed volume in the standby list can still hold its device object.
	g.PurgeStandbyList()

	state = g.ReadOutput(waitStopped, 2*time.Minute)

	if strings.Contains(state, "STOPPED") {
		report.Logf("WinLUKS unloaded after purging standby list (cached pages of a closed volume)")
	}

	return state
}

// listHolders lists what might still be holding the driver: open handles for its devices, and the
// volumes of the filter manager, which once kept a reference to the disk device of a dismounted
// volume.
func listHolders(g *vm.Guest) string {
	holders := g.ReadOutput(vm.Handles+` -a WinLUKS 2>&1 | Select-Object -First 20
'--- fltmc volumes'; fltmc volumes 2>&1 | Select-Object -First 30`, 3*time.Minute)

	return report.Tail(holders, 3000)
}

// rawOnlyLinger is the start of the message if WinLUKS stays loaded, and all volumes that the
// filter manager still has on WinLUKS' devices are RAW ones. While Driver Verifier simulates low
// resources this is caused by Windows. If mounting a filesystem fails because of a lack of memory
// Windows mounts RAW instead. When this gets dismounted the filter manager's volume can be left
// behind, which holds the device. In kernel dumps this was FLT_FSTYPE_RAW with one stream left, and
// RAW's own device was gone. We only accept this in tests for low resources.
const rawOnlyLinger = "WinLUKS's image stays loaded, held only by RAW volumes Windows mounted on its devices"

// ntfsLinger is the start of the message if WinLUKS can't be unloaded, and all volumes that Windows
// still has on its devices are closed NTFS ones. If a disk gets pulled out while files are being
// read, NTFS sometimes keeps the volume forever. This also happens on a plain USB disk (4 out of 13
// times, compared to 3 out of 13 with LUKS). It sometimes does so after a normal close if many
// files and directories were deleted just before. Kernel dumps show that the streams of the deleted
// directories and $LogFile are left. On a plain disk these volumes were gone after 30 s. In this
// state NTFS doesn't send anything to WinLUKS, so it doesn't matter how it would respond, and it
// refuses FSCTL_INVALIDATE_VOLUMES.
const ntfsLinger = "WinLUKS can't unload, held only by NTFS volumes that Windows keeps after the close"

// listVolumes returns the filter manager's volumes on WinLUKS devices if there are any and all of
// them have this filesystem. Otherwise it returns "".
func listVolumes(g *vm.Guest, system string) string {
	var volumes []string

	for _, line := range strings.Split(g.ReadOutput(`fltmc volumes 2>&1`, time.Minute), "\n") {
		_, volume, ok := strings.Cut(line, `\Device\WinLuksVolume`)

		if !ok {
			continue
		}

		fields := strings.Fields(volume)

		if len(fields) < 2 || !strings.EqualFold(fields[1], system) { // fltmc prints "Raw"
			return ""
		}

		volumes = append(volumes, `\Device\WinLuksVolume`+fields[0])
	}

	return strings.Join(volumes, " ")
}
