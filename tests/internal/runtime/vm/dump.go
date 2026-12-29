// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
)

const (
	debugger = `C:\wl\dbg\cdb.exe`
	symbols  = `srv*C:\wl\sym*https://msdl.microsoft.com/download/symbols`
	dumpFile = `C:\Windows\MEMORY.DMP`
)

// Handles is the command for listing open handles (Sysinternals), without its arguments.
const Handles = `& C:\wl\dbg\handle64.exe -accepteula -nobanner`

// CrashDump does the same as Machine.CrashDump.
func (g *Guest) CrashDump(commands ...string) (string, error) {
	return g.m.CrashDump(commands...)
}

// MarkStuck records that a test has found a request in the guest that doesn't end. From then on
// Responds returns this, and callers take a dump to see who is holding what.
func (g *Guest) MarkStuck() {
	g.m.stuck.Store(true)
}

// AnalyzeDump runs the debugger's !analyze and any other commands on the dump of the last crash.
func (g *Guest) AnalyzeDump(commands ...string) (string, error) {
	// Windows creates MEMORY.DMP during the next start, partly after the user has been logged on
	r, err := g.RunPS(fmt.Sprintf(`
for ($i = 0; $i -lt 120; $i++) {
    try { [IO.File]::Open('%[1]s', 'Open', 'Read', 'None').Close(); break } catch { Start-Sleep 1 }
}
if ($i -eq 120) { throw "Windows wrote no dump" }
& '%[2]s' -z '%[1]s' -y '%[3]s' -c '%[4]s; q' 2>&1 | Out-String -Width 200`,
		dumpFile, debugger, symbols, strings.ReplaceAll(strings.Join(append([]string{"!analyze -v"}, commands...), "; "), "'", "''")), 15*time.Minute)

	if err == nil && r.Code != 0 && r.Stdout == "" {
		err = errors.New(r.Stderr)
	}

	if dir := os.Getenv("WLTEST_KEEP_DUMP"); dir != "" {
		report.Logf("keeping the dump: %v", g.saveDump(dir))
	}

	if _, analysis, ok := strings.Cut(r.Stdout, "Bugcheck Analysis"); ok {
		r.Stdout = analysis
	}

	lines := strings.Split(r.Stdout, "\n")
	lines = slices.DeleteFunc(lines, func(l string) bool { return strings.HasPrefix(l, "NatVis script") })

	return nameFunctions(strings.Join(lines, "\n"), g.m.Dist), err
}

// saveDump copies the dump of the last crash to a directory of the host, so that we can look at it
// again later.
func (g *Guest) saveDump(dir string) error {
	f, err := os.Create(filepath.Join(dir, time.Now().Format("150405")+".dmp"))

	if err != nil {
		return err
	}

	defer f.Close()

	return g.m.agent().GetFile(dumpFile, f)
}
