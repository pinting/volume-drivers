// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package enc

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

// LUKS is the WinLUKS encryption layer.
type LUKS struct{}

func init() {
	register(LUKS{})
}

var luksLogProblems = regexp.MustCompile(`self-test FAILED|differs from software|leak`)

func (LUKS) Name() string {
	return "luks"
}
func (LUKS) DriverName() string {
	return "winluks.sys"
}
func (LUKS) Encrypted() bool {
	return true
}

// AllowRemovable sets whether WinLUKS opens containers on USB and removable disks, as
// "winluks install" with or without --allow-removable does.
func AllowRemovable(g *vm.Guest, allow bool) error {
	v := 0

	if allow {
		v = 1
	}

	_, err := g.MustRunPS(fmt.Sprintf(`$k = 'HKLM:\SYSTEM\CurrentControlSet\Services\winluks\Parameters'
if (-not (Test-Path $k)) { New-Item $k | Out-Null }
Set-ItemProperty $k AllowRemovable %d -Type DWord`, v), time.Minute)

	return err
}

func (LUKS) Installed(g *vm.Guest) error {
	// (opening its device starts the driver, which tests its ciphers first)
	rc, out, err := g.Winluks("status", vm.WinluksOpts{Timeout: 2 * time.Minute})

	if err != nil || rc != 0 {
		return fmt.Errorf("WinLUKS doesn't work (%d): %v: %s", rc, err, out)
	}

	_, log, err := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute})

	if err == nil && luksLogProblems.MatchString(log) {
		err = fmt.Errorf("WinLUKS's log: %s", log)
	}

	return err
}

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

func (LUKS) Cleanup(g *vm.Guest) (left Left) {
	if _, _, err := g.Winluks("close --all --force", vm.WinluksOpts{Timeout: 5 * time.Minute}); err != nil {
		left.Problems = append(left.Problems, "winluks close --all failed: "+err.Error())
	}

	_, out, err := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute})

	if err != nil {
		left.Problems = append(left.Problems, "reading WinLUKS's log: "+err.Error())
	}

	left.Log = "--- winluks ---\n" + out

	for _, line := range strings.Split(out, "\n") {
		if luksLogProblems.MatchString(line) {
			left.Problems = append(left.Problems, "WinLUKS driver log: "+strings.TrimSpace(line))
		}
	}

	stuck, known := unload(g)
	left.Known = known

	if stuck != "" {
		left.Problems = append(left.Problems, stuck)
		// a dump may tell who holds the device: a volume of the filter manager's, or a thread that's still in a driver
		// (there's nothing left to do in this Windows anyway)
		analysis, err := g.CrashDump("!fltkd.volumes", "!stacks 2 winluks", "!stacks 2 btrfs", "!stacks 2 winext4")

		if err != nil {
			analysis = "no dump: " + err.Error()
		}

		left.Problems = append(left.Problems, report.Tail(analysis, 12000))
	}

	return left
}

// unload has the idle driver stop, and says why it doesn't, or why its image stays. known: see rawOnlyLinger.
func unload(g *vm.Guest) (stuck, known string) {
	const waitStopped = `
for ($i = 0; $i -lt 60; $i++) {
    $state = (sc.exe query winluks | Select-String STATE)
    if ($state -match 'STOPPED') { break }
    Start-Sleep -Milliseconds 250
}
"DRIVER_STATE: $state"
`

	out := g.ReadOutput("sc.exe stop winluks | Out-Null\n"+waitStopped, 2*time.Minute)

	if !strings.Contains(out, "STOPPED") {
		// Cached standby pages of a closed volume may still hold its device object.
		g.PurgeStandbyList()

		out = g.ReadOutput(waitStopped, 2*time.Minute)

		if strings.Contains(out, "STOPPED") {
			report.Logf("WinLUKS unloaded after purging standby list (cached pages of a closed volume)")
		}
	}

	if !strings.Contains(out, "STOPPED") {
		// who still has it: open handles to its devices, and the volumes the filter manager still has (it once
		// kept a reference to the disk device of a dismounted volume)
		held := g.ReadOutput(vm.Handles+` -a WinLUKS 2>&1 | Select-Object -First 20
'--- fltmc volumes'; fltmc volumes 2>&1 | Select-Object -First 30`, 3*time.Minute)

		return "idle WinLUKS driver did not unload (leaked device object?): " + strings.TrimSpace(out) + "\nwhat holds it:\n" + report.Tail(held, 3000), ""
	}

	img := strings.TrimSpace(g.ReadOutput(imageLoaded, 3*time.Minute))

	if secs, gone := strings.CutPrefix(img, "UNLOADED "); gone {
		if secs != "0" {
			report.Logf("WinLUKS's image unloaded %s s after the driver stopped", secs)
		}

		return "", ""
	}

	// STOPPED, yet the image stays: DriverUnload ran, but a deleted volume device object is still
	// referenced, and until it goes no new instance can load ("can't open the driver", error 2).
	// That's a reference leak (WinExt4 once kept the one the I/O manager takes for each mount),
	// unless only RAW volumes hold it.
	if raw := rawWinluksVolumes(g); raw != "" {
		return "", rawOnlyLinger + ": " + raw
	}

	return "WinLUKS is stopped but its image stayed loaded for 20 s: a closed volume's device object is still referenced", ""
}

// rawOnlyLinger starts the problem reported when WinLUKS's image stays loaded and the filter
// manager volumes left on WinLUKS's devices are all RAW ones. Under Driver Verifier's
// low-resources simulation that is Windows' doing: a file system's mount that fails for want
// of memory makes Windows mount RAW, and RAW's teardown can leave the filter manager's volume,
// which holds the device (seen in kernel dumps: FLT_FSTYPE_RAW, a stream left, RAW's own
// device gone). It passes in low-resources tests only.
const rawOnlyLinger = "WinLUKS's image stays loaded, held only by RAW volumes Windows mounted on its devices"

// rawWinluksVolumes lists the filter manager's volumes on WinLUKS devices if there are some and
// all of them are RAW; else "".
func rawWinluksVolumes(g *vm.Guest) string {
	out := g.ReadOutput(`fltmc volumes 2>&1`, time.Minute)
	var raw []string

	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)

		for i, w := range f {
			if !strings.HasPrefix(w, `\Device\WinLuksVolume`) {
				continue
			}

			if i+1 >= len(f) || !strings.EqualFold(f[i+1], "RAW") { // fltmc says "Raw"
				return ""
			}

			raw = append(raw, w)
		}
	}

	return strings.Join(raw, " ")
}

func (LUKS) PrepareDisk(req DiskRequest) (*PreparedDisk, error) {
	format := req.LUKSFormat

	if format.Version == 0 {
		format = luks.Default()
	}

	var plainPath string

	if req.HostMade && req.FS != nil {
		plainPath = filepath.Join(req.WorkDir, req.Name+"_plain_payload.img")

		defer os.Remove(plainPath)

		if err := req.FS.Mkfs(plainPath, req.Size, fs.Label(req.Label), format.EncSector(), req.HostFiles); err != nil {
			return nil, fmt.Errorf("making %s payload for %s: %w", req.FS.Windows(), req.Name, err)
		}
	}

	imgPath := filepath.Join(req.WorkDir, req.Name+".luks")
	ct, err := luks.Create(req.Name, imgPath, []byte(DefaultPassphrase), format, req.Size, plainPath)

	if err != nil {
		return nil, fmt.Errorf("creating LUKS container %s: %w", req.Name, err)
	}

	hdrHash, err := image.RegionSHA256(ct.Path, 0, ct.DataOffset)

	if err != nil {
		return nil, fmt.Errorf("hashing LUKS header for %s: %w", req.Name, err)
	}

	return &PreparedDisk{
		Image:      ct.Path,
		DiskSector: req.DiskSector,
		Container:  ct,
		HeaderHash: hdrHash,
	}, nil
}

func (LUKS) Mount(g *vm.Guest, target MountTarget) (*MountResult, error) {
	pass := DefaultPassphrase
	dev := fmt.Sprintf("disk%d", target.DiskNumber)
	rc, out, err := g.Winluks(fmt.Sprintf("open %s --letter %s", dev, target.Letter), vm.WinluksOpts{Passphrase: &pass})

	if err != nil {
		return nil, fmt.Errorf("winluks open %s: %w", dev, err)
	}

	if rc != 0 {
		return nil, fmt.Errorf("winluks open %s --letter %s failed (rc=%d):\n%s", dev, target.Letter, rc, out)
	}

	volNum, ok := luks.VolumeNumber(out)

	if !ok {
		return nil, fmt.Errorf("winluks open %s produced no volume number:\n%s", dev, out)
	}

	if target.Initialize && target.FS != nil {
		if err := initialized(g, target, out); err != nil {
			return nil, err
		}
	}

	return &MountResult{VolumeNumber: volNum, Output: out}, nil
}

// initialized formats a new volume that WinLUKS just opened; one made on the host must be there.
func initialized(g *vm.Guest, target MountTarget, openOutput string) error {
	switch {
	case !target.HostMade:
		return FormatVolume(g, target.Letter, target.FS, target.Label)
	case target.FS.Caps().OwnVolumes:
		if err := g.WaitDrive(target.Letter, 30*time.Second); err != nil {
			return fmt.Errorf("host-made %s wasn't mounted: %w", target.FS.Windows(), err)
		}
	case !fs.Recognized(target.FS, openOutput):
		return fmt.Errorf("host-made %s was not recognized on disk %d:\n%s", target.FS.Windows(), target.DiskNumber, openOutput)
	}

	return nil
}

func (LUKS) Unmount(g *vm.Guest, target MountTarget) error {
	const inUse = 4 // winluks.exe's exit code
	rc, out, err := g.Winluks("close "+target.Letter+":", vm.WinluksOpts{})

	if err == nil && rc == inUse {
		// Defender or the indexer may still hold files they opened when the volume came (seen: all
		// files of a damaged Btrfs volume); a user would try again a little later.
		if held := strings.TrimSpace(g.ReadOutput(fmt.Sprintf(`%s %s:\ 2>&1 | Select-Object -First 12`, vm.Handles, target.Letter), time.Minute)); held != "" {
			report.Logf("winluks close %s: in use; handles:\n%s", target.Letter, held)
		}

		t0 := time.Now()

		wait.Until(time.Minute, time.Second, func() bool {
			rc, out, err = g.Winluks("close "+target.Letter+":", vm.WinluksOpts{})

			return err != nil || rc != inUse
		})

		if err == nil && rc == 0 {
			report.Logf("winluks close %s: in use at first, closed %.0f s later", target.Letter, time.Since(t0).Seconds())
		}
	}

	if err != nil {
		return err
	}

	if rc != 0 {
		// the driver log says why (e.g. what FSCTL_LOCK_VOLUME returned)
		_, dlog, _ := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute})

		return fmt.Errorf("winluks close %s: failed (rc=%d):\n%s\nWinLUKS driver log, last lines:\n%s", target.Letter, rc, out, report.Tail(dlog, 800))
	}

	return nil
}

func (LUKS) ExtractFS(disk *PreparedDisk, outPath string, move bool) error {
	if move {
		return disk.Container.MoveTo(outPath)
	}

	return disk.Container.DecryptTo(outPath, "", 0)
}

func (LUKS) ReadFSRegion(disk *PreparedDisk, off, n int64) ([]byte, error) {
	return disk.Container.DecryptRegion(off, n, "", 0)
}

func (LUKS) FSSize(disk *PreparedDisk) (int64, error) {
	return disk.Container.PayloadSize, nil
}

func (LUKS) CheckIntegrity(disk *PreparedDisk) error {
	if disk.Container == nil || disk.HeaderHash == "" {
		return nil
	}

	got, err := image.RegionSHA256(disk.Container.Path, 0, disk.Container.DataOffset)

	if err != nil {
		return fmt.Errorf("hashing LUKS header %s: %w", disk.Container.Name, err)
	}

	if got != disk.HeaderHash {
		return fmt.Errorf("LUKS header changed on %s", disk.Container.Name)
	}

	return nil
}
