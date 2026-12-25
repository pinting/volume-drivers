// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/enc"
	targetfs "volume-drivers.test/internal/targets/fs"
)

// What the tests need in Windows, as layers of the VM's system disk (see vm.Layer).

// installDir is where dist/ is copied to in the guest: what a user downloads.
const installDir = `C:\install`

// desktopLayer turns on what the base image goes without, for tests on a Windows as users have it.
var desktopLayer = vm.Layer{Name: "desktop", Key: "2", Make: func(m *vm.Machine) error {
	if _, err := m.Guest.MustPS(`$ErrorActionPreference = 'Stop'
foreach ($l in Get-Content C:\wl\services-off.txt) {
    $n, $mark = $l -split '\s+'
    if ($mark -ne 'desktop') { continue }
    $p = "HKLM:\SYSTEM\CurrentControlSet\Services\$n"
    if (Test-Path $p) {
        # (file system filters and the boot driver of Defender start with Windows)
        $start = switch ($n) { 'WdBoot' { 0 } 'WdFilter' { 0 } 'WdNisDrv' { 3 } 'WdNisSvc' { 3 } default { 2 } }
        reg.exe add "HKLM\SYSTEM\CurrentControlSet\Services\$n" /v Start /t REG_DWORD /d $start /f | Out-Null
    }
}
$k = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
Set-ItemProperty $k Shell explorer.exe
Set-ItemProperty $k AutoRestartShell 1 -Type DWord`, 5*time.Minute); err != nil {
		return err
	}

	if err := m.Reboot(); err != nil {
		return err
	}

	// freshly built drivers and test programs would look suspicious. The test volumes are scanned, also what
	// the programs that aren't named here open on them
	_, err := m.Guest.MustPS(`for ($i = 0; $i -lt 60 -and -not (Get-Process explorer -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
if ($i -eq 60) { throw 'no Explorer' }
if ((Get-Service WinDefend).Status -ne 'Running') { throw 'Defender does not run' }
Add-MpPreference -ExclusionPath C:\install,C:\inst,C:\opt,C:\winluks,C:\fstests,C:\ifstest,C:\hlkstorage,C:\Windows\System32\drivers\winluks.sys,C:\Windows\System32\drivers\winext4.sys,C:\Windows\System32\drivers\btrfs.sys -ExclusionProcess winluks.exe,blktest.exe,fsx.exe,ejector.exe,e4diag.exe,e4test.exe,fsbench.exe,shared.exe,through.exe,lan.exe`, 5*time.Minute)

	return err
}}

// driversLayer has the drivers built in root, installed by the installer that users run, and the test programs.
func driversLayer(root string) (vm.Layer, error) {
	dist, tools := filepath.Join(root, "dist"), filepath.Join(root, "build", "guest")
	key := sha256.New()
	var toolFiles []string

	for _, dir := range []string{dist, tools} {
		if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}

			isTool := filepath.Dir(p) == tools && slices.Contains([]string{".exe", ".sys"}, filepath.Ext(p)) && d.Name() != "wlagent.exe"

			if dir == tools && !isTool {
				if filepath.Dir(p) != tools {
					return fs.SkipDir // (CMake's)
				}

				return nil
			}

			if isTool {
				toolFiles = append(toolFiles, p)
			}

			b, err := os.ReadFile(p)

			fmt.Fprintf(key, "%s %x\n", p, sha256.Sum256(b))

			return err
		}); err != nil {
			return vm.Layer{}, fmt.Errorf("%w (run make build)", err)
		}
	}

	// (the tests call it where their own programs are)
	toolFiles = append(toolFiles, filepath.Join(dist, "luks", "winluks.exe"))

	return vm.Layer{Name: "drivers", Key: "3 " + hex.EncodeToString(key.Sum(nil)), Make: func(m *vm.Machine) error {
		g := m.Guest

		if err := g.PushTree(dist, installDir); err != nil {
			return err
		}

		if err := g.Push(g.ToolDir, toolFiles...); err != nil {
			return err
		}

		// most test disks are USB ones, which the drivers leave alone by default
		rc, out, err := g.Run(`cmd /c "`+installDir+`\install.bat --uid 1000 --allow-removable 2>&1 <nul"`, 10*time.Minute)

		if err != nil {
			return err
		}

		if rc != 0 {
			return fmt.Errorf("install.bat failed (%d):\n%s", rc, report.Tail(out, 3000))
		}

		if err := m.Reboot(); err != nil {
			return err
		}

		return Installed(g)
	}}, nil
}

// Installed checks that each of the drivers is there and has started well.
func Installed(g *vm.Guest) error {
	for _, l := range enc.All() {
		if err := l.Installed(g); err != nil {
			return err
		}
	}

	for _, d := range targetfs.Drivers() {
		if err := d.Installed(g); err != nil {
			return err
		}
	}

	return nil
}

// Driver Verifier's checks.
const (
	// the standard ones, I/O verification, deadlock detection, DMA and security checks
	verifierFlags = "0x209BB"
	// and the random failures of the drivers' allocations: 2 %, from a minute after the boot
	lowResourcesFlags = "0x209BF"
	lowResources      = ` /faults 200 '""' '""' 1`
)

// verifierLayer has Driver Verifier watch drivers; low: and make their allocations fail.
func verifierLayer(low bool, drivers []string) vm.Layer {
	// (a single command: /faults alone resets /flags, and vice versa)
	name, script := "verifier", "verifier /flags "+verifierFlags

	if low {
		name, script = "lowresources", "verifier /flags "+lowResourcesFlags+lowResources
	}

	script += " /driver " + strings.Join(drivers, " ")

	return vm.Layer{Name: name, Key: script, Make: func(m *vm.Machine) error {
		if _, err := m.Guest.PS(script, 2*time.Minute); err != nil { // (it exits with 2: "reboot")
			return err
		}

		if err := m.Reboot(); err != nil {
			return err
		}

		out := m.Guest.Out("verifier /querysettings", 2*time.Minute)

		for _, d := range drivers {
			if !strings.Contains(strings.ToLower(out), d) {
				return fmt.Errorf("Driver Verifier doesn't watch %s:\n%s", d, out)
			}
		}

		return nil
	}}
}

// Profile says what kind of Windows the tests run on.
type Profile struct {
	Desktop      bool     // with Explorer, Defender, the indexer, ...
	Verify       []string // the drivers that Driver Verifier watches
	LowResources bool     // and whose allocations it makes fail
}

// profileOf is the kind of Windows that a test runs on.
func (e *Env) profileOf(t *Test) Profile {
	p := e.Profile
	p.Desktop = p.Desktop || t.Desktop

	return p
}

// Use boots a Windows with the drivers.
func (e *Env) Use(p Profile) error {
	drivers, err := driversLayer(e.Root)

	if err != nil {
		return err
	}

	var layers []vm.Layer

	if p.Desktop {
		layers = append(layers, desktopLayer)
	}

	layers = append(layers, drivers)

	if len(p.Verify) > 0 {
		layers = append(layers, verifierLayer(p.LowResources, p.Verify))
	}

	if err := e.VM.Use(layers...); err != nil {
		return err
	}

	e.current, e.dirty = p, ""

	e.VM.Log()

	return nil
}

// spoil says that Windows isn't what the next test expects any more: it gets a new one.
func (e *Env) spoil(why string) {
	if e.dirty == "" {
		e.dirty = why
	}
}

// FetchSuite ensures a third-party test suite is downloaded under build/, running its
// fetch script from tests/thirdparty/ if marker is missing.
func (c *Ctx) FetchSuite(script, marker string) string {
	path := filepath.Join(c.Root, "build", marker)

	if _, err := os.Stat(path); err == nil {
		return path
	}

	r, err := hostexec.Run(nil, 2*time.Hour, filepath.Join(c.Root, "tests", "thirdparty", script))

	c.Must(err, "%s", script)
	c.Expect(r.Code == 0, "%s failed:\n%s", script, r.Output())

	return path
}
