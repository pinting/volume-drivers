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
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/enc"
	targetfs "volume-drivers.test/internal/targets/fs"
)

// The layers of the VM's system disk (see vm.Layer), containing what the tests need in Windows.

// installDir is where dist/ gets copied to in the guest. This is what users download.
const installDir = `C:\install`

// desktopLayer enables what's disabled in the base image, for tests that need a normal Windows.
var desktopLayer = vm.Layer{Name: "desktop", Key: "2", Make: makeDesktop}

func makeDesktop(m *vm.Machine) error {
	if _, err := m.Guest.MustRunPS(enableDesktopScript, 5*time.Minute); err != nil {
		return err
	}

	if err := m.Reboot(); err != nil {
		return err
	}

	_, err := m.Guest.MustRunPS(checkDesktopScript, 5*time.Minute)

	return err
}

const enableDesktopScript = `$ErrorActionPreference = 'Stop'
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
Set-ItemProperty $k AutoRestartShell 1 -Type DWord`

const checkDesktopScript = `for ($i = 0; $i -lt 60 -and -not (Get-Process explorer -ErrorAction SilentlyContinue); $i++) { Start-Sleep 1 }
if ($i -eq 60) { throw 'no Explorer' }
if ((Get-Service WinDefend).Status -ne 'Running') { throw 'Defender does not run' }
# freshly built drivers and test programs would look suspicious. The test volumes are scanned, also what
# the programs that aren't named here open on them
Add-MpPreference -ExclusionPath C:\install,C:\inst,C:\opt,C:\winluks,C:\fstests,C:\ifstest,C:\hlkstorage,C:\Windows\System32\drivers\winluks.sys,C:\Windows\System32\drivers\winext4.sys,C:\Windows\System32\drivers\btrfs.sys -ExclusionProcess winluks.exe,blktest.exe,fsx.exe,ejector.exe,e4diag.exe,e4test.exe,fsbench.exe,shared.exe,through.exe,lan.exe`

// createDriversLayer returns a layer with the drivers from root, installed using the same installer
// as for users, and with the test programs.
func createDriversLayer(root string) (vm.Layer, error) {
	dist, build := filepath.Join(root, "dist"), filepath.Join(root, "build", "guest")
	files, err := listFiles(dist)

	if err != nil {
		return vm.Layer{}, err
	}

	tools, err := listTools(build)

	if err != nil {
		return vm.Layer{}, err
	}

	key, err := hashFiles(append(files, tools...))

	if err != nil {
		return vm.Layer{}, err
	}

	tools = append(tools, filepath.Join(dist, "luks", "winluks.exe")) // tests run it from the directory with their programs
	layer := vm.Layer{
		Name: "drivers",
		Key:  "3 " + key,
		Make: func(m *vm.Machine) error { return installDrivers(m, dist, tools) },
	}

	return layer, nil
}

func listFiles(dir string) ([]string, error) {
	var files []string

	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, path)
		}

		return err
	})

	if err != nil {
		return nil, fmt.Errorf("failed to list the drivers (run make build): %w", err)
	}

	return files, nil
}

// listTools returns the test programs and drivers in CMake's build directory. The agent isn't
// included, as it's part of the base image.
func listTools(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)

	if err != nil {
		return nil, fmt.Errorf("failed to list the test programs (run make build): %w", err)
	}

	var tools []string

	for _, entry := range entries {
		name := entry.Name()

		if ext := filepath.Ext(name); (ext == ".exe" || ext == ".sys") && name != "wlagent.exe" {
			tools = append(tools, filepath.Join(dir, name))
		}
	}

	return tools, nil
}

// hashFiles returns a hash of the names and contents of several files.
func hashFiles(paths []string) (string, error) {
	hash := sha256.New()

	for _, path := range paths {
		data, err := os.ReadFile(path)

		if err != nil {
			return "", err
		}

		fmt.Fprintf(hash, "%s %x\n", path, sha256.Sum256(data))
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

func installDrivers(m *vm.Machine, dist string, tools []string) error {
	guest := m.Guest

	if err := guest.PushTree(dist, installDir); err != nil {
		return err
	}

	if err := guest.Push(guest.ToolDir, tools...); err != nil {
		return err
	}

	// Most test disks are USB ones, for which the drivers need to be told that this is allowed.
	code, out, err := guest.Run(`cmd /c "`+installDir+`\install.bat --uid 1000 --allow-removable 2>&1 <nul"`, 10*time.Minute)

	if err != nil {
		return err
	}

	if code != 0 {
		return fmt.Errorf("install.bat failed (%d):\n%s", code, report.Tail(out, 3000))
	}

	if err := m.Reboot(); err != nil {
		return err
	}

	return CheckInstalled(guest)
}

// CheckInstalled checks that all drivers are installed and running.
func CheckInstalled(guest *vm.Guest) error {
	for _, layer := range enc.List() {
		if err := layer.CheckInstalled(guest); err != nil {
			return err
		}
	}

	for _, driver := range targetfs.ListDrivers() {
		if err := driver.CheckInstalled(guest); err != nil {
			return err
		}
	}

	return nil
}

// Flags for Driver Verifier.
const (
	// the standard ones, plus I/O verification, deadlock detection, DMA and security checks
	verifierFlags = "0x209BB"
	// the same, plus random failures for 2% of the drivers' allocations, starting a minute after
	// booting
	lowResourcesFlags = "0x209BF"
	lowResources      = ` /faults 200 '""' '""' 1`
)

// createVerifierLayer returns a layer in which Driver Verifier checks these drivers. If low is set
// it also makes their allocations fail.
func createVerifierLayer(low bool, drivers []string) vm.Layer {
	name, options := "verifier", "/flags "+verifierFlags

	if low {
		name, options = "lowresources", "/flags "+lowResourcesFlags+lowResources
	}

	// This has to be a single command, as /faults on its own resets /flags and the other way round.
	script := "verifier " + options + " /driver " + strings.Join(drivers, " ")

	return vm.Layer{
		Name: name,
		Key:  script,
		Make: func(m *vm.Machine) error { return startVerifier(m, script, drivers) },
	}
}

func startVerifier(m *vm.Machine, script string, drivers []string) error {
	if _, err := m.Guest.RunPS(script, 2*time.Minute); err != nil { // the exit code is 2, meaning that a reboot is needed
		return err
	}

	if err := m.Reboot(); err != nil {
		return err
	}

	settings := m.Guest.ReadOutput("verifier /querysettings", 2*time.Minute)

	for _, driver := range drivers {
		if !strings.Contains(strings.ToLower(settings), driver) {
			return fmt.Errorf("Driver Verifier doesn't watch %s:\n%s", driver, settings)
		}
	}

	return nil
}

// Profile describes the type of Windows that the tests run on.
type Profile struct {
	Desktop      bool     // include Explorer, Defender, the indexer, ...
	Verify       []string // drivers to be checked by Driver Verifier
	LowResources bool     // also make their allocations fail
}

// getProfile returns the type of Windows needed by a test.
func (e *Env) getProfile(t *Test) Profile {
	p := e.Profile
	p.Desktop = p.Desktop || t.Desktop

	return p
}

// Use boots a Windows with the drivers.
func (e *Env) Use(p Profile) error {
	var layers []vm.Layer

	if p.Desktop {
		layers = append(layers, desktopLayer)
	}

	drivers, err := createDriversLayer(e.Root)

	if err != nil {
		return err
	}

	layers = append(layers, drivers)

	if len(p.Verify) > 0 {
		layers = append(layers, createVerifierLayer(p.LowResources, p.Verify))
	}

	if err := e.VM.Use(layers...); err != nil {
		return err
	}

	e.current = p
	e.dirty = ""

	e.VM.LogSetup()

	return nil
}

// spoil records that Windows is no longer in the state expected by the next test, which will get a
// new one.
func (e *Env) spoil(why string) {
	if e.dirty == "" {
		e.dirty = why
	}
}
