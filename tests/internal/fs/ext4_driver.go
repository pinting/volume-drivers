// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/ext4img"
	"volume-drivers.test/internal/report"
	"volume-drivers.test/internal/vm"
)

// Compile-time check that Ext4 implements Driver.
var _ Driver = Ext4{}

// Ext4Volume describes a mounted volume reported by WinExt4's e4diag tool.
type Ext4Volume struct {
	GUID   string   // \\?\Volume{...}\
	Disk   int      // backing disk number (-1 if unknown)
	Part   int      // partition number (0 for whole-disk volume)
	Paths  []string // assigned drive letters (X:\) and mount points
	Serial string
	Label  string
}

// Letter returns the volume's first drive letter ("" if none).
func (v Ext4Volume) Letter() string {
	for _, p := range v.Paths {
		if len(p) == 3 && p[1] == ':' {
			return p[:1]
		}
	}
	return ""
}

var (
	ext4VolLine     = regexp.MustCompile(`^VOL (\S+) disk=(-?\d+) part=(-?\d+) paths=(\S*) serial=(\S+) label=(.*)$`)
	ext4LogProblems = regexp.MustCompile(`(?i)corrupt|bugcheck|assert`)
)

// DistDir returns the directory containing WinExt4's built driver artifacts.
func (Ext4) DistDir(repoRoot string) string {
	return filepath.Join(repoRoot, "ext4", "dist")
}

// Deploy installs WinExt4 via its INF if missing, updates winext4.sys if changed,
// reboots when necessary, and checks that the driver starts with zero self-test failures.
func (e Ext4) Deploy(m *vm.Machine, repoRoot string) (string, error) {
	if _, err := os.Stat(filepath.Join(e.DistDir(repoRoot), "winext4.sys")); err != nil {
		return "", nil // driver not built
	}
	g := m.Guest
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$src = '%[1]s\winext4.sys'
$dst = "$env:SystemRoot\System32\drivers\winext4.sys"
$reboot = $false

if (-not (Get-Service winext4 -ErrorAction SilentlyContinue)) {
    Start-Process -Wait rundll32.exe -ArgumentList 'setupapi.dll,InstallHinfSection DefaultInstall.NTamd64 128 %[1]s\winext4.inf'
    if (-not (Get-Service winext4 -ErrorAction SilentlyContinue)) {
        throw 'installing winext4.inf created no service'
    }
    $reboot = $true
}

$srcHash = (Get-FileHash $src).Hash
$dstHash = (Get-FileHash $dst -ErrorAction SilentlyContinue).Hash
if ($srcHash -ne $dstHash) {
    if (Test-Path $dst) {
        Move-Item -Force $dst ('%[1]s\winext4-old-' + [guid]::NewGuid() + '.sys.del')
    }
    Copy-Item $src $dst
    $reboot = $true
}

if ((Get-Service winext4).Status -ne 'Running') {
    $reboot = $true
}
"REBOOT=$reboot"
`, g.ToolDir)

	res, err := g.PS(script, 5*time.Minute)
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "", fmt.Errorf("installing WinExt4: %s", res.Stderr)
	}

	msg := "WinExt4: driver is current\n"
	if strings.Contains(res.Stdout, "REBOOT=True") {
		if err := m.Reboot(15 * time.Minute); err != nil {
			return "", fmt.Errorf("rebooting after WinExt4 install: %w", err)
		}
		msg = "WinExt4: installed, guest rebooted\n"
	}

	st, err := g.PS(g.ToolDir+`\e4diag.exe stats; "RC=$LASTEXITCODE"`, time.Minute)
	if err != nil {
		return "", err
	}
	if !strings.Contains(st.Stdout, "RC=0") || !strings.Contains(st.Stdout, "self_test_failures=0") {
		return "", fmt.Errorf("WinExt4 did not start cleanly: %s %s", st.Stdout, st.Stderr)
	}
	return msg, nil
}

// Cleanup verifies WinExt4 holds no mounted volumes, volume devices, or leaked pool
// allocations once all test disks are unplugged, and scans its debug log for errors.
func (Ext4) Cleanup(g *vm.Guest, expectCorruption bool) (string, []string) {
	st := ReadExt4Stats(g)
	if st == nil {
		return "", nil
	}
	for i := 0; i < 30; i++ {
		st = ReadExt4Stats(g)
		if st["mounted"] == "0" && st["volume_devices"] == "0" && st["pool_allocations"] == "0" {
			break
		}
		if i == 15 {
			// Cached file pages of an unplugged volume hold file/volume refs until purged.
			g.PurgeStandbyList()
		}
		time.Sleep(time.Second)
	}

	log := ReadExt4Log(g)
	var problems []string
	if st["mounted"] != "0" || st["volume_devices"] != "0" || st["pool_allocations"] != "0" {
		problems = append(problems, fmt.Sprintf(
			"WinExt4 leaked resources after disks were unplugged: %s mounted, %s volume devices, %s pool allocations (%s bytes)",
			st["mounted"], st["volume_devices"], st["pool_allocations"], st["pool_bytes"],
		))
	}
	if !expectCorruption {
		for _, line := range strings.Split(log, "\n") {
			if ext4LogProblems.MatchString(line) {
				problems = append(problems, "WinExt4 log: "+strings.TrimSpace(line))
			}
		}
	}
	return "--- winext4 ---\n" + log, problems
}

// MountOwnVolume brings the disk online, waits for WinExt4's volume provider to mount
// partition part, and reassigns its drive letter to letter.
func (Ext4) MountOwnVolume(g *vm.Guest, disk, part int, letter string) error {
	if _, err := g.MustPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $false -ErrorAction SilentlyContinue", disk), 5*time.Minute); err != nil {
		return err
	}
	vol, ok := WaitExt4Volume(g, disk, part, 2*time.Minute)
	if !ok {
		return fmt.Errorf("WinExt4 mounted nothing on disk %d partition %d:\n%s", disk, part, ReadExt4Log(g))
	}

	var moveOut string
	if vol.Letter() != letter {
		var sb strings.Builder
		for _, p := range vol.Paths {
			fmt.Fprintf(&sb, "mountvol %s /D; \"delete %s: rc=$LASTEXITCODE\"\n", strings.TrimSuffix(p, `\`), p)
		}
		fmt.Fprintf(&sb, "mountvol %s: '%s'; \"create %s: rc=$LASTEXITCODE\"\n", letter, vol.GUID, letter)
		r, err := g.PS(sb.String(), time.Minute)
		if err != nil {
			return err
		}
		moveOut = r.Stdout
	}

	waitScript := fmt.Sprintf(`
for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }
if (Test-Path %[1]s:\) { 'READY' } else { & %[2]s\e4diag.exe volumes; mountvol | Select-Object -Last 12 }
`, letter, g.ToolDir)
	r, err := g.PS(waitScript, 2*time.Minute)
	if err != nil {
		return err
	}
	if !strings.Contains(r.Stdout, "READY") {
		return fmt.Errorf("no file system at %s: after moving letter of disk %d part %d:\n%s\n%s\n%s",
			letter, disk, part, moveOut, r.Stdout, report.Tail(ReadExt4Log(g), 2000))
	}
	return nil
}

// UnmountOwnVolume cleanly locks/dismounts letter:, takes disk offline, and waits until
// WinExt4 tears down the volume device.
func (Ext4) UnmountOwnVolume(g *vm.Guest, disk int, letter string) error {
	// e4test offline holds the locked/dismounted volume handle across Set-Disk -IsOffline
	// so Windows cannot silently remount the ext4 volume before the disk goes offline.
	cmd := fmt.Sprintf(`cmd /c "%s\e4test.exe offline %s %d 2>&1"; "RC=$LASTEXITCODE"`, g.ToolDir, letter, disk)
	r, err := g.PS(cmd, 5*time.Minute)
	if err != nil {
		return err
	}
	if !strings.Contains(r.Stdout, "RC=0") || !strings.Contains(r.Stdout, "OFFLINE_OK") {
		return fmt.Errorf("dismounting %s: (disk %d) failed:\n%s", letter, disk, report.Tail(r.Stdout, 2000))
	}
	waitScript := fmt.Sprintf(`
for ($i = 0; $i -lt 60 -and (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }
if (Test-Path %[1]s:\) { throw '%[1]s: is still present with its disk offline' }
`, letter)
	_, err = g.MustPS(waitScript, 5*time.Minute)
	return err
}

// ---- WinExt4 guest inspection helpers ----

// ListExt4Volumes lists all volumes currently mounted by WinExt4.
func ListExt4Volumes(g *vm.Guest) ([]Ext4Volume, error) {
	r, err := g.PS(g.ToolDir+`\e4diag.exe volumes`, time.Minute)
	if err != nil {
		return nil, err
	}
	var out []Ext4Volume
	for _, line := range strings.Split(r.Stdout, "\n") {
		m := ext4VolLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		v := Ext4Volume{GUID: m[1], Serial: m[5], Label: m[6]}
		v.Disk, _ = strconv.Atoi(m[2])
		v.Part, _ = strconv.Atoi(m[3])
		for _, p := range strings.Split(m[4], "|") {
			if p != "" {
				v.Paths = append(v.Paths, p)
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// WaitExt4Volume polls until WinExt4 mounts a volume on (disk, part).
func WaitExt4Volume(g *vm.Guest, disk, part int, timeout time.Duration) (Ext4Volume, bool) {
	for deadline := time.Now().Add(timeout); ; time.Sleep(time.Second) {
		vols, err := ListExt4Volumes(g)
		if err == nil {
			for _, v := range vols {
				if v.Disk == disk && v.Part == part {
					return v, true
				}
			}
		}
		if time.Now().After(deadline) {
			return Ext4Volume{}, false
		}
	}
}

// ReadExt4Log reads and drains WinExt4's in-kernel diagnostic log buffer.
func ReadExt4Log(g *vm.Guest) string {
	r, err := g.PS(g.ToolDir+`\e4diag.exe log`, time.Minute)
	if err != nil {
		return "(couldn't read WinExt4 log: " + err.Error() + ")"
	}
	return r.Stdout
}

// ReadExt4Stats returns WinExt4's diagnostic counters, or nil if the driver is not loaded.
func ReadExt4Stats(g *vm.Guest) map[string]string {
	r, err := g.PS(g.ToolDir+`\e4diag.exe stats; "RC=$LASTEXITCODE"`, time.Minute)
	if err != nil || !strings.Contains(r.Stdout, "RC=0") {
		return nil
	}
	stats := map[string]string{}
	for _, line := range strings.Split(r.Stdout, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			stats[k] = v
		}
	}
	return stats
}

// WalkExt4Tree walks root in the guest via e4diag walk and parses the e4walk manifest.
func WalkExt4Tree(g *vm.Guest, root string) (ext4img.Tree, error) {
	outFile := g.ToolDir + `\walk.txt`
	cmd := fmt.Sprintf(`cmd /c "%s\e4diag.exe walk %s > %s 2> %s.err"; "RC=$LASTEXITCODE"; Get-Content -Raw %s.err`,
		g.ToolDir, root, outFile, outFile, outFile)
	r, err := g.PS(cmd, time.Hour)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(r.Stdout, "RC=0") {
		return nil, fmt.Errorf("e4diag walk %s: %s", root, strings.TrimSpace(r.Stdout))
	}
	data, err := g.Fetch(outFile)
	if err != nil {
		return nil, fmt.Errorf("fetching walk of %s: %w", root, err)
	}
	return ext4img.Parse(string(data))
}
