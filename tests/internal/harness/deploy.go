// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// drivers returns the file system drivers of this run: all but those that are deployed on
// demand and not tested.
func (e *Env) drivers() []fs.Driver {
	var out []fs.Driver
	for _, d := range fs.Drivers() {
		if _, ok := d.(fs.OnDemand); !ok || e.tests(d) {
			out = append(out, d)
		}
	}
	return out
}

// tests says whether this run tests a file system.
func (e *Env) tests(f fs.FileSystem) bool {
	return slices.ContainsFunc(e.Tested, func(t fs.FileSystem) bool { return t.Name() == f.Name() })
}

// distFiles gathers all built binaries (.exe, .sys, .inf) from every registered
// encryption layer, file system driver, and the guest test tools directory.
func (e *Env) distFiles() ([]string, error) {
	dirs := []string{filepath.Join(e.Root, "build", "guest")}
	for _, layer := range enc.All() {
		dirs = append(dirs, layer.DistDir(e.Root))
	}
	for _, drv := range e.drivers() {
		dirs = append(dirs, drv.DistDir(e.Root))
	}

	var files []string
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w (run make build)", dir, err)
		}
		for _, ent := range ents {
			if slices.Contains([]string{".exe", ".sys", ".inf"}, filepath.Ext(ent.Name())) {
				files = append(files, filepath.Join(dir, ent.Name()))
			}
		}
	}
	sort.Strings(files)
	return files, nil
}

// excludeFromDefender keeps Defender's ML heuristics off our tool folders, installed drivers and
// test binaries, so that freshly built unsigned ones aren't quarantined mid-run. Mounted test
// volumes remain scanned (IfsTest's Virus group relies on it), and so are the files that programs
// missing below open: a user's programs aren't excluded either.
func (e *Env) excludeFromDefender() {
	paths := []string{`C:\winluks`, `C:\fstests`, `C:\ifstest`, `C:\hlkstorage`}
	for _, layer := range enc.All() {
		if d := layer.DriverName(); d != "" {
			paths = append(paths, `C:\Windows\System32\drivers\`+d)
		}
	}
	for _, drv := range e.drivers() {
		paths = append(paths, `C:\Windows\System32\drivers\`+drv.DriverName())
	}
	_, _ = e.VM.Guest.PS("Add-MpPreference -ExclusionPath '"+strings.Join(paths, "','")+"' "+
		"-ExclusionProcess 'winluks.exe','blktest.exe','fsx.exe','ejector.exe','e4diag.exe','e4test.exe','fsbench.exe','shared.exe','through.exe','lan.exe' "+
		"-ErrorAction SilentlyContinue; Remove-MpThreat -ErrorAction SilentlyContinue", 2*time.Minute)
}

// shrinkOverlay gives host memory back. The guest's C: is a copy-on-write overlay in host RAM
// (tmpfs): Windows Update would download over a gigabyte into it after every boot. Turn it off
// (the base image stays as it is: this is redone on each overlay), drop what it downloaded and
// hand the freed space back to the host (TRIM punches it out of the overlay).
func (e *Env) shrinkOverlay() {
	_, _ = e.VM.Guest.PS(`$p = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU'
New-Item $p -Force | Out-Null
Set-ItemProperty $p NoAutoUpdate 1 -Type DWord
$d = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization'
New-Item $d -Force | Out-Null
Set-ItemProperty $d DODownloadMode 0 -Type DWord
foreach ($s in 'wuauserv','UsoSvc','DoSvc') {
  Stop-Service $s -Force -ErrorAction SilentlyContinue
  Set-Service $s -StartupType Disabled -ErrorAction SilentlyContinue
}
# maintenance when idle: a cleanup that fails and starts over, and a "defrag" that moves what C:
# holds (seen: 9 GB more in the overlay within 20 minutes)
Set-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Schedule\Maintenance' MaintenanceDisabled 1 -Type DWord -ErrorAction SilentlyContinue
Disable-ScheduledTask -TaskPath '\Microsoft\Windows\Servicing\' -TaskName StartComponentCleanup -ErrorAction SilentlyContinue | Out-Null
Disable-ScheduledTask -TaskPath '\Microsoft\Windows\Defrag\' -TaskName ScheduledDefrag -ErrorAction SilentlyContinue | Out-Null
Remove-Item C:\Windows\LiveKernelReports\*.dmp -Force -ErrorAction SilentlyContinue
$dl = 'C:\Windows\SoftwareDistribution\Download'
Remove-Item "$dl\*" -Recurse -Force -ErrorAction SilentlyContinue
# a full kernel dump of an earlier run is as big as a good part of the guest's memory (the
# minidumps stay, for kd); and hibernation, page file and logs come and go: what Windows has
# freed since goes back to the host each run (seen: the overlay at 15 GB, the host out of memory)
Remove-Item C:\Windows\MEMORY.DMP -Force -ErrorAction SilentlyContinue
Optimize-Volume -DriveLetter C -ReTrim -ErrorAction SilentlyContinue`, 5*time.Minute)
}

// disableAutomaticRepair: power cuts and bugchecks are what the tests are about; after a few of
// them Windows would boot into Automatic Repair, which shuts the VM down in the end.
func (e *Env) disableAutomaticRepair() error {
	_, err := e.VM.Guest.MustPS(`bcdedit /set '{default}' recoveryenabled no
if (!$?) { throw 'bcdedit: recoveryenabled' }
bcdedit /set '{default}' bootstatuspolicy ignoreallfailures
if (!$?) { throw 'bcdedit: bootstatuspolicy' }`, time.Minute)
	if err != nil {
		return fmt.Errorf("turning Automatic Repair off: %w", err)
	}
	return nil
}

// Deploy prepares Windows for the tests, pushes all built drivers and guest tools into the VM
// and runs each registered encryption layer's and file system driver's Deploy hook.
func (e *Env) Deploy() (string, error) {
	files, err := e.distFiles()
	if err != nil {
		return "", err
	}
	e.VM.OwnResets() // (the ones before this run aren't its)
	defer func() {
		if resets := e.VM.OwnResets(); len(resets) > 0 {
			report.Logf("WARNING: Windows went down by itself while the drivers were deployed: %s", strings.Join(resets, "; "))
		}
	}()
	e.excludeFromDefender()
	e.shrinkOverlay()
	if err := e.disableAutomaticRepair(); err != nil {
		return "", err
	}
	if err := e.VM.Guest.Push(e.VM.Guest.ToolDir, files...); err != nil {
		return "", err
	}

	var out strings.Builder
	for _, layer := range enc.All() {
		msg, err := layer.Deploy(e.VM, e.Root)
		if err != nil {
			return "", fmt.Errorf("deploying encryption layer %s: %w", layer.Name(), err)
		}
		out.WriteString(msg)
	}
	for _, drv := range fs.Drivers() {
		if od, ok := drv.(fs.OnDemand); ok && !e.tests(drv) {
			if err := od.Remove(e.VM); err != nil {
				return "", fmt.Errorf("removing %s: %w", drv.Name(), err)
			}
		}
	}
	for _, drv := range e.drivers() {
		msg, err := drv.Deploy(e.VM, e.Root)
		if err != nil {
			return "", fmt.Errorf("deploying file system driver %s: %w", drv.Name(), err)
		}
		out.WriteString(msg)
	}
	return out.String(), nil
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
