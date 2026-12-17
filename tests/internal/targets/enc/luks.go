// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package enc

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/luks"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
)

// LUKS is the WinLUKS encryption layer.
type LUKS struct{}

func init() { register(LUKS{}) }

var (
	luksVolRE       = regexp.MustCompile(`\(volume (\d+)`)
	luksLogProblems = regexp.MustCompile(`self-test FAILED|differs from software|leak`)
)

func (LUKS) Name() string        { return "luks" }
func (LUKS) DriverName() string  { return "winluks.sys" }
func (LUKS) Encrypted() bool     { return true }
func (LUKS) DistDir(root string) string {
	return filepath.Join(root, "luks", "dist")
}

// AllowRemovable sets whether WinLUKS opens containers on USB and removable disks, as
// "winluks install" with or without --allow-removable does.
func AllowRemovable(g *vm.Guest, allow bool) error {
	v := 0
	if allow {
		v = 1
	}
	_, err := g.MustPS(fmt.Sprintf(`$k = 'HKLM:\SYSTEM\CurrentControlSet\Services\winluks\Parameters'
if (-not (Test-Path $k)) { New-Item $k | Out-Null }
Set-ItemProperty $k AllowRemovable %d -Type DWord`, v), time.Minute)
	return err
}

func (LUKS) Deploy(m *vm.Machine, _ string) (string, error) {
	g := m.Guest
	_, _, _ = g.Winluks("close --all --force", vm.WinluksOpts{Timeout: 2 * time.Minute})
	_, _, _ = g.Winluks("uninstall", vm.WinluksOpts{Timeout: 2 * time.Minute})
	rc, out, err := g.Winluks("install", vm.WinluksOpts{Timeout: 2 * time.Minute})
	if err != nil {
		return "", err
	}
	if rc != 0 && (strings.Contains(out, "error 32") || strings.Contains(out, "error 1072")) {
		// the old driver is still loaded (stop pending: cached pages of a closed volume, or
		// WinBtrfs, hold its device object), or its service is to be deleted when it goes: its image can be renamed, not replaced. Move it away
		// and reboot, as WinExt4's deploy does.
		report.Logf("WinLUKS: the old driver is still loaded, replacing it across a reboot")
		g.PurgeStandbyList()
		_, _ = g.PS(fmt.Sprintf(`$d = "$env:SystemRoot\System32\drivers\winluks.sys"
if (Test-Path $d) { Move-Item -Force $d ('%s\winluks-old-' + [guid]::NewGuid() + '.sys.del') }`, g.ToolDir), time.Minute)
		if err := m.Reboot(15 * time.Minute); err != nil {
			return "", fmt.Errorf("rebooting to replace WinLUKS: %w", err)
		}
		// right after the boot the first start may still fail (seen: error 2): retry
		for attempt := 0; attempt < 3; attempt++ {
			_, _, _ = g.Winluks("uninstall", vm.WinluksOpts{Timeout: 2 * time.Minute})
			if rc, out, err = g.Winluks("install", vm.WinluksOpts{Timeout: 2 * time.Minute}); err != nil {
				return "", err
			}
			if rc == 0 {
				break
			}
			time.Sleep(5 * time.Second)
		}
	}
	if rc != 0 || !strings.Contains(out, "self-test passed") {
		return "", fmt.Errorf("WinLUKS install failed (rc=%d): %s", rc, out)
	}
	// most test disks are USB ones, which WinLUKS refuses by default. Not with the option of
	// "winluks install": an older build (--root) doesn't know it
	if err := AllowRemovable(g, true); err != nil {
		return "", err
	}
	return out, nil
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
  Start-Sleep 1
}
"UNLOADED {0:N0}" -f ((Get-Date) - $t0).TotalSeconds
`

func (LUKS) Cleanup(g *vm.Guest, fsys fs.FileSystem) (string, []string) {
	var problems []string
	if _, _, err := g.Winluks("close --all --force", vm.WinluksOpts{Timeout: 5 * time.Minute}); err != nil {
		problems = append(problems, "winluks close --all failed: "+err.Error())
	}

	var driverLog string
	if _, out, err := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute}); err == nil {
		driverLog = out
	} else {
		driverLog = "(couldn't read WinLUKS driver log: " + err.Error() + ")"
	}

	if fsys == nil || !fsys.Caps().KeepsDevices {
		problems = append(problems, unload(g)...)
	}

	for _, line := range strings.Split(driverLog, "\n") {
		if luksLogProblems.MatchString(line) {
			problems = append(problems, "WinLUKS driver log: "+strings.TrimSpace(line))
		}
	}
	return driverLog, problems
}

// unload verifies that the idle driver unloads, and restarts the guest if it doesn't.
func unload(g *vm.Guest) (problems []string) {
	// Verify the idle WinLUKS driver unloads cleanly (a leaked device object keeps it in STOP_PENDING).
	const waitStopped = `
for ($i = 0; $i -lt 15; $i++) {
    $state = (sc.exe query winluks | Select-String STATE)
    if ($state -match 'STOPPED') { break }
    Start-Sleep 1
}
"DRIVER_STATE: $state"
`
	out := g.Out("sc.exe stop winluks | Out-Null\n"+waitStopped, 2*time.Minute)
	if !strings.Contains(out, "STOPPED") {
		// Cached standby pages of a closed volume may still hold its device object.
		g.PurgeStandbyList()
		out = g.Out(waitStopped, 2*time.Minute)
		if strings.Contains(out, "STOPPED") {
			report.Logf("WinLUKS unloaded after purging standby list (cached pages of a closed volume)")
		}
	}
	if !strings.Contains(out, "STOPPED") {
		problems = append(problems, "idle WinLUKS driver did not unload (leaked device object?): "+strings.TrimSpace(out))
		// who still has it, before the restart takes the evidence away: open handles to its devices, and the
		// volumes the filter manager still has (it once kept a reference to the disk device of a dismounted volume)
		held := g.Out(`if (Test-Path C:\dbg\h\handle64.exe) { & C:\dbg\h\handle64.exe -accepteula -nobanner -a WinLUKS 2>&1 | Select-Object -First 20 }
'--- fltmc volumes'; fltmc volumes 2>&1 | Select-Object -First 30`, 3*time.Minute)
		report.Logf("WinLUKS won't unload; what holds it:\n%s", report.Tail(held, 3000))
		// Where the guest is set up for kernel debugging (C:\dbg\keep), a kernel dump shows the rest: the
		// stuck threads and the references. A rare hang is gone after the restart, and so is the evidence.
		// One dump at a time: a full dump is as big as a good part of the guest's memory.
		if strings.Contains(g.Out(`Test-Path C:\dbg\keep`, time.Minute), "True") {
			const keep = `C:\dbg\keep\stuck.dmp`
			if err := g.CrashDump(keep, 15*time.Minute); err == nil {
				report.Logf("WinLUKS won't unload: kernel dump in %s (the guest restarted; kd -z)", keep)
				return problems
			} else {
				report.Logf("WinLUKS won't unload: no kernel dump (%v); restarting", err)
			}
		}
		// it can't be opened any more: without a restart every later test would fail too
		if err := g.ColdReboot(15 * time.Minute); err != nil {
			problems = append(problems, "rebooting to unload WinLUKS: "+err.Error())
		}
	} else if img := g.Out(imageLoaded, 3*time.Minute); !strings.Contains(img, "UNLOADED") {
		// STOPPED, yet the image stays: DriverUnload ran, but a deleted volume device object
		// is still referenced, and until it goes no new instance can load ("can't open the
		// driver", error 2). That's a reference leak (WinExt4 once kept the one the I/O
		// manager takes for each mount): a failure. Restart so that the next test starts
		// with a driver that loads (cold: many warm resets wear out the emulated TPM).
		// Held by nothing but RAW volumes? Windows mounts RAW on a volume whose file system failed
		// its mount (for want of memory, under the low-resources simulation), and RAW's teardown
		// can leave a filter manager volume holding the device: Windows' own doing (see
		// RawOnlyLinger). Not worth a 15-minute dump either.
		if raw := rawWinluksVolumes(g); raw != "" {
			problems = append(problems, RawOnlyLinger+": "+raw)
			if err := g.ColdReboot(15 * time.Minute); err != nil {
				problems = append(problems, "rebooting to unload WinLUKS: "+err.Error())
			}
			return problems
		}
		problems = append(problems, "WinLUKS is stopped but its image stayed loaded for 20 s: a closed volume's device object is still referenced")
		// a kernel dump shows who holds the device object (!object, !devobj), as for a driver that won't stop
		if strings.Contains(g.Out(`Test-Path C:\dbg\keep`, time.Minute), "True") {
			const keep = `C:\dbg\keep\stuck.dmp`
			if err := g.CrashDump(keep, 15*time.Minute); err == nil {
				report.Logf("WinLUKS's image stays loaded: kernel dump in %s (the guest restarted; kd -z)", keep)
				return problems
			} else {
				report.Logf("WinLUKS's image stays loaded: no kernel dump (%v); restarting", err)
			}
		}
		if err := g.ColdReboot(15 * time.Minute); err != nil {
			problems = append(problems, "rebooting to unload WinLUKS: "+err.Error())
		}
	} else if secs := strings.TrimPrefix(strings.TrimSpace(img), "UNLOADED "); secs != "0" {
		report.Logf("WinLUKS's image unloaded %s s after the driver stopped", secs)
	}

	return problems
}

// RawOnlyLinger starts the problem reported when WinLUKS's image stays loaded and the filter
// manager volumes left on WinLUKS's devices are all RAW ones. Under Driver Verifier's
// low-resources simulation that is Windows' doing: a file system's mount that fails for want
// of memory makes Windows mount RAW, and RAW's teardown can leave the filter manager's volume,
// which holds the device (seen in kernel dumps: FLT_FSTYPE_RAW, a stream left, RAW's own
// device gone). The runner lets it pass in low-resources tests only.
const RawOnlyLinger = "WinLUKS's image stays loaded, held only by RAW volumes Windows mounted on its devices"

// rawWinluksVolumes lists the filter manager's volumes on WinLUKS devices if there are some and
// all of them are RAW; else "".
func rawWinluksVolumes(g *vm.Guest) string {
	out := g.Out(`fltmc volumes 2>&1`, time.Minute)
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
	pass := req.Passphrase
	if pass == "" {
		pass = DefaultPassphrase
	}
	sector := req.DiskSector
	if sector == 0 {
		sector = 512
	}

	var plainPath string
	if req.HostMade && req.FS != nil {
		plainPath = filepath.Join(req.WorkDir, req.Name+"_plain_payload.img")
		defer os.Remove(plainPath)
		label := req.Label
		if len(label) > 11 {
			label = label[:11]
		}
		if err := req.FS.Mkfs(plainPath, req.Size, label, format.EncSector(), req.HostFiles); err != nil {
			return nil, fmt.Errorf("making %s payload for %s: %w", req.FS.Windows(), req.Name, err)
		}
	}

	imgPath := filepath.Join(req.WorkDir, req.Name+".luks")
	ct, err := luks.Create(req.Name, imgPath, []byte(pass), format, req.Size, plainPath)
	if err != nil {
		return nil, fmt.Errorf("creating LUKS container %s: %w", req.Name, err)
	}
	hdrHash, err := image.RegionSHA256(ct.Path, 0, ct.DataOffset)
	if err != nil {
		return nil, fmt.Errorf("hashing LUKS header for %s: %w", req.Name, err)
	}
	return &PreparedDisk{
		Image:      ct.Path,
		DiskSector: sector,
		Container:  ct,
		HeaderHash: hdrHash,
	}, nil
}

func (LUKS) Mount(g *vm.Guest, target MountTarget) (*MountResult, error) {
	pass := target.Passphrase
	if pass == "" {
		pass = DefaultPassphrase
	}
	dev := fmt.Sprintf("disk%d", target.DiskNumber)
	rc, out, err := g.Winluks(fmt.Sprintf("open %s --letter %s", dev, target.Letter), vm.WinluksOpts{Passphrase: &pass})
	if err != nil {
		return nil, fmt.Errorf("winluks open %s: %w", dev, err)
	}
	if rc != 0 {
		return nil, fmt.Errorf("winluks open %s --letter %s failed (rc=%d):\n%s", dev, target.Letter, rc, out)
	}
	m := luksVolRE.FindStringSubmatch(out)
	if m == nil {
		return nil, fmt.Errorf("winluks open %s produced no volume number:\n%s", dev, out)
	}
	volNum, _ := strconv.Atoi(m[1])

	if target.Initialize && target.FS != nil {
		if target.HostMade {
			if target.FS.Caps().OwnVolumes {
				wait := fmt.Sprintf(`for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }; if (-not (Test-Path %[1]s:\)) { throw 'no file system at %[1]s:' }`, target.Letter)
				if _, err := g.MustPS(wait, 2*time.Minute); err != nil {
					return nil, fmt.Errorf("host-made %s was not mounted at %s:: %w", target.FS.Windows(), target.Letter, err)
				}
			} else if !fs.Recognized(target.FS, out) {
				return nil, fmt.Errorf("host-made %s was not recognized on %s:\n%s", target.FS.Windows(), dev, out)
			}
		} else {
			if err := formatVolume(g, target.Letter, target.FS, target.Label); err != nil {
				return nil, err
			}
		}
	}
	return &MountResult{VolumeNumber: volNum, Output: out}, nil
}

func (LUKS) Unmount(g *vm.Guest, target MountTarget) error {
	rc, out, err := g.Winluks("close "+target.Letter+":", vm.WinluksOpts{})
	if err != nil {
		return err
	}
	// "in use" (4): Defender or the indexer may still hold files they opened when the volume
	// came (seen: all files of a damaged Btrfs volume); a user would try again a little later
	if rc == 4 {
		// who (Sysinternals Handle, when it's there: C:\dbg\h)
		if r, err := g.PS(fmt.Sprintf(`if (Test-Path C:\dbg\h\handle64.exe) { & C:\dbg\h\handle64.exe -accepteula -nobanner %s:\ 2>&1 | Select-Object -First 12 }`, target.Letter), time.Minute); err == nil && strings.TrimSpace(r.Stdout) != "" {
			report.Logf("winluks close %s: in use; handles:\n%s", target.Letter, strings.TrimSpace(r.Stdout))
		}
	}
	for t0 := time.Now(); rc == 4 && time.Since(t0) < time.Minute; {
		time.Sleep(5 * time.Second)
		if rc, out, err = g.Winluks("close "+target.Letter+":", vm.WinluksOpts{}); err != nil {
			return err
		}
		if rc == 0 {
			report.Logf("winluks close %s: in use at first, closed %.0f s later", target.Letter, time.Since(t0).Seconds())
		}
	}
	if rc != 0 {
		// the driver log says why (e.g. what FSCTL_LOCK_VOLUME returned)
		_, dlog, _ := g.Winluks("log", vm.WinluksOpts{Timeout: time.Minute})
		return fmt.Errorf("winluks close %s: failed (rc=%d):\n%s\nWinLUKS driver log, last lines:\n%s", target.Letter, rc, out, report.Tail(dlog, 800))
	}
	return nil
}

func (LUKS) ExtractFS(disk *PreparedDisk, outPath string) error {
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
