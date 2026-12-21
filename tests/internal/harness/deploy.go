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
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/fs"
)

// drivers returns the file system drivers of this run: all but those that are deployed on
// demand and not tested.
func (e *Env) drivers() []fs.Driver {
	var out []fs.Driver
	for _, d := range fs.Drivers() {
		if _, ok := d.(fs.OnDemand); ok && !slices.ContainsFunc(e.Tested, func(f fs.FileSystem) bool { return f.Name() == d.Name() }) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// distFiles gathers all built binaries (.exe, .sys, .inf) from every registered
// encryption layer, file system driver, and the guest test tools directory.
func (e *Env) distFiles() ([]string, error) {
	var dirs []string
	seen := map[string]bool{}
	addDir := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	for _, layer := range enc.All() {
		addDir(layer.DistDir(e.Root))
	}
	for _, drv := range e.drivers() {
		addDir(drv.DistDir(e.Root))
	}
	addDir(filepath.Join(e.Root, "build", "guest"))

	var files []string
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w (run make build)", dir, err)
		}
		for _, ent := range ents {
			name := ent.Name()
			if strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".sys") || strings.HasSuffix(name, ".inf") {
				files = append(files, filepath.Join(dir, name))
			}
		}
	}
	sort.Strings(files)
	return files, nil
}

// Deploy pushes all built drivers and guest tools into the VM and runs each registered
// encryption layer's and file system driver's Deploy hook.
func (e *Env) Deploy() (string, error) {
	g := e.VM.Guest
	files, err := e.distFiles()
	if err != nil {
		return "", err
	}

	// Exclude our tool folders, installed drivers, and test binaries from Defender's
	// ML heuristics so freshly built unsigned binaries aren't quarantined mid-run.
	// Mounted test volumes remain scanned (IfsTest's Virus group relies on it).
	exclPaths := []string{`'C:\winluks'`, `'C:\fstests'`, `'C:\ifstest'`, `'C:\hlkstorage'`}
	for _, layer := range enc.All() {
		if d := layer.DriverName(); d != "" {
			exclPaths = append(exclPaths, fmt.Sprintf(`'C:\Windows\System32\drivers\%s'`, d))
		}
	}
	for _, drv := range e.drivers() {
		if d := drv.DriverName(); d != "" {
			exclPaths = append(exclPaths, fmt.Sprintf(`'C:\Windows\System32\drivers\%s'`, d))
		}
	}
	exclScript := fmt.Sprintf(
		"Add-MpPreference -ExclusionPath %s "+
			"-ExclusionProcess 'winluks.exe','blktest.exe','fsx.exe','ejector.exe','e4diag.exe','e4test.exe','fsbench.exe' "+
			"-ErrorAction SilentlyContinue; Remove-MpThreat -ErrorAction SilentlyContinue",
		strings.Join(exclPaths, ","),
	)
	_, _ = g.PS(exclScript, 2*time.Minute)

	// The guest's C: is a copy-on-write overlay in host RAM (tmpfs): Windows Update would
	// download over a gigabyte into it after every boot. Turn it off (the base image stays
	// as it is: this is redone on each overlay), drop what it downloaded and hand the freed
	// space back to the host (TRIM punches it out of the overlay).
	_, _ = g.PS(`$p = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU'
New-Item $p -Force | Out-Null
Set-ItemProperty $p NoAutoUpdate 1 -Type DWord
$d = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization'
New-Item $d -Force | Out-Null
Set-ItemProperty $d DODownloadMode 0 -Type DWord
foreach ($s in 'wuauserv','UsoSvc','DoSvc') {
  Stop-Service $s -Force -ErrorAction SilentlyContinue
  Set-Service $s -StartupType Disabled -ErrorAction SilentlyContinue
}
$dl = 'C:\Windows\SoftwareDistribution\Download'
Remove-Item "$dl\*" -Recurse -Force -ErrorAction SilentlyContinue
# a full kernel dump of an earlier run is as big as a good part of the guest's memory (the
# minidumps stay, for kd); and hibernation, page file and logs come and go: what Windows has
# freed since goes back to the host each run (seen: the overlay at 15 GB, the host out of memory)
Remove-Item C:\Windows\MEMORY.DMP -Force -ErrorAction SilentlyContinue
Optimize-Volume -DriveLetter C -ReTrim -ErrorAction SilentlyContinue`, 5*time.Minute)

	// Power cuts and bugchecks are what the tests are about: after a few of them Windows
	// would boot into Automatic Repair, which shuts the VM down in the end.
	if r, err := g.PS(`bcdedit /set '{default}' recoveryenabled no
if (!$?) { exit 1 }
bcdedit /set '{default}' bootstatuspolicy ignoreallfailures
if (!$?) { exit 1 }`, time.Minute); err != nil {
		return "", fmt.Errorf("turning Automatic Repair off: %w", err)
	} else if r.Code != 0 {
		return "", fmt.Errorf("turning Automatic Repair off: %s%s", r.Stdout, r.Stderr)
	}

	if err := g.Push(g.ToolDir, files...); err != nil {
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
		if od, ok := drv.(fs.OnDemand); ok && !slices.ContainsFunc(e.drivers(), func(d fs.Driver) bool { return d.Name() == drv.Name() }) {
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
