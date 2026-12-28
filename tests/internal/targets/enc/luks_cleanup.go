// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package enc

import (
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// imageLoaded prints LOADED if winluks.sys is still mapped in the kernel 20 s after the
// driver stopped, else the seconds it took to go (UNLOADED <s>). The image outlives
// STOPPED until the last reference to its deleted device objects goes: a few seconds after
// an NTFS volume closes (lazy closes of the file system's stream files); after WinExt4
// mounts, not before the next boot (still there after minutes).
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

// analyzeHolders crashes Windows: a dump may tell who holds the device: a volume of the filter manager's, or a thread
// that's still in a driver. (There's nothing left to do in this Windows anyway.)
func analyzeHolders(g *vm.Guest) string {
	// (the end is what's kept: the most telling comes last)
	analysis, err := g.CrashDump("!stacks 2 btrfs", "!stacks 2 winext4", "!stacks 2 winluks", "!fltkd.volumes",
		`!drvobj \Driver\winluks 1`)

	if err != nil {
		return "no dump: " + err.Error()
	}

	return report.Tail(analysis, 12000)
}

// waitStopped waits until the driver has stopped, and prints its state.
const waitStopped = `
for ($i = 0; $i -lt 60; $i++) {
    $state = (sc.exe query winluks | Select-String STATE)
    if ($state -match 'STOPPED') { break }
    Start-Sleep -Milliseconds 250
}
"DRIVER_STATE: $state"
`

// unload has the idle driver stop. It returns why the driver doesn't, or why its image stays; or else a known problem
// of Windows' (see rawOnlyLinger, ntfsLinger).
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

	// STOPPED, yet the image stays: DriverUnload ran, but a deleted volume device object is still
	// referenced, and until it goes no new instance can load ("can't open the driver", error 2).
	// That's a reference leak (WinExt4 once kept the one the I/O manager takes for each mount),
	// unless only RAW volumes hold it.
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

	// Cached standby pages of a closed volume may still hold its device object.
	g.PurgeStandbyList()

	state = g.ReadOutput(waitStopped, 2*time.Minute)

	if strings.Contains(state, "STOPPED") {
		report.Logf("WinLUKS unloaded after purging standby list (cached pages of a closed volume)")
	}

	return state
}

// listHolders shows who still has the driver: open handles to its devices, and the volumes the filter manager still
// has (it once kept a reference to the disk device of a dismounted volume).
func listHolders(g *vm.Guest) string {
	holders := g.ReadOutput(vm.Handles+` -a WinLUKS 2>&1 | Select-Object -First 20
'--- fltmc volumes'; fltmc volumes 2>&1 | Select-Object -First 30`, 3*time.Minute)

	return report.Tail(holders, 3000)
}

// rawOnlyLinger starts the problem reported when WinLUKS's image stays loaded and the filter
// manager volumes left on WinLUKS's devices are all RAW ones. Under Driver Verifier's
// low-resources simulation that is Windows' doing: a file system's mount that fails for want
// of memory makes Windows mount RAW, and RAW's teardown can leave the filter manager's volume,
// which holds the device (seen in kernel dumps: FLT_FSTYPE_RAW, a stream left, RAW's own
// device gone). It passes in low-resources tests only.
const rawOnlyLinger = "WinLUKS's image stays loaded, held only by RAW volumes Windows mounted on its devices"

// ntfsLinger starts the problem reported when WinLUKS can't unload and Windows has nothing but closed NTFS volumes on
// its devices. NTFS keeps some volumes for good whose disk was pulled out while files were read, on a plain USB disk as
// well (4 of 13 there, 3 of 13 inside LUKS). After a close it does so at times when many files and folders were deleted
// just before (kernel dumps: the streams of the deleted folders and of $LogFile are left); on a plain disk those
// volumes went within 30 s. It sends nothing to WinLUKS then, whatever that answers, and refuses
// FSCTL_INVALIDATE_VOLUMES.
const ntfsLinger = "WinLUKS can't unload, held only by NTFS volumes that Windows keeps after the close"

// listVolumes lists the filter manager's volumes on WinLUKS devices if there are some and all of them have that file
// system; else "".
func listVolumes(g *vm.Guest, system string) string {
	var volumes []string

	for _, line := range strings.Split(g.ReadOutput(`fltmc volumes 2>&1`, time.Minute), "\n") {
		_, volume, ok := strings.Cut(line, `\Device\WinLuksVolume`)

		if !ok {
			continue
		}

		fields := strings.Fields(volume)

		if len(fields) < 2 || !strings.EqualFold(fields[1], system) { // fltmc says "Raw"
			return ""
		}

		volumes = append(volumes, `\Device\WinLuksVolume`+fields[0])
	}

	return strings.Join(volumes, " ")
}
