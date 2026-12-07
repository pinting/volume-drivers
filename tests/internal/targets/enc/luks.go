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

func (LUKS) Deploy(m *vm.Machine, _ string) (string, error) {
	g := m.Guest
	_, _, _ = g.Winluks("close --all --force", vm.WinluksOpts{Timeout: 2 * time.Minute})
	_, _, _ = g.Winluks("uninstall", vm.WinluksOpts{Timeout: 2 * time.Minute})
	rc, out, err := g.Winluks("install", vm.WinluksOpts{Timeout: 2 * time.Minute})
	if err != nil {
		return "", err
	}
	if rc != 0 || !strings.Contains(out, "self-test passed") {
		return "", fmt.Errorf("WinLUKS install failed (rc=%d): %s", rc, out)
	}
	return out, nil
}

func (LUKS) Cleanup(g *vm.Guest) (string, []string) {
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
	}

	for _, line := range strings.Split(driverLog, "\n") {
		if luksLogProblems.MatchString(line) {
			problems = append(problems, "WinLUKS driver log: "+strings.TrimSpace(line))
		}
	}
	return driverLog, problems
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
	if rc != 0 {
		return fmt.Errorf("winluks close %s: failed (rc=%d):\n%s", target.Letter, rc, out)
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
