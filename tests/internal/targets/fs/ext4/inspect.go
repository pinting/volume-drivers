// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

// Volume describes a mounted volume reported by WinExt4's e4diag tool.
type Volume struct {
	GUID   string   // \\?\Volume{...}\
	Disk   int      // backing disk number (-1 if unknown)
	Part   int      // partition number (0 for whole-disk volume)
	Paths  []string // assigned drive letters (X:\) and mount points
	Serial string
	Label  string
}

// Letter returns the volume's first drive letter ("" if none).
func (v Volume) Letter() string {
	for _, p := range v.Paths {
		if len(p) == 3 && p[1] == ':' {
			return p[:1]
		}
	}
	return ""
}

var ext4VolLine = regexp.MustCompile(`^VOL (\S+) disk=(-?\d+) part=(-?\d+) paths=(\S*) serial=(\S+) label=(.*)$`)

// ListVolumes lists all volumes currently mounted by WinExt4.
func ListVolumes(g *vm.Guest) ([]Volume, error) {
	r, err := g.PS(g.ToolDir+`\e4diag.exe volumes`, time.Minute)
	if err != nil {
		return nil, err
	}
	var out []Volume
	for _, line := range strings.Split(r.Stdout, "\n") {
		m := ext4VolLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		v := Volume{GUID: m[1], Serial: m[5], Label: m[6]}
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

// WaitVolume polls until WinExt4 mounts a volume on (disk, part).
func WaitVolume(g *vm.Guest, disk, part int, timeout time.Duration) (Volume, bool) {
	for deadline := time.Now().Add(timeout); ; time.Sleep(time.Second) {
		vols, err := ListVolumes(g)
		if err == nil {
			for _, v := range vols {
				if v.Disk == disk && v.Part == part {
					return v, true
				}
			}
		}
		if time.Now().After(deadline) {
			return Volume{}, false
		}
	}
}

// ReadLog reads and drains WinExt4's in-kernel diagnostic log buffer.
func ReadLog(g *vm.Guest) string {
	r, err := g.PS(g.ToolDir+`\e4diag.exe log`, time.Minute)
	if err != nil {
		return "(couldn't read WinExt4 log: " + err.Error() + ")"
	}
	return r.Stdout
}

// ReadStats returns WinExt4's diagnostic counters, or nil if the driver is not loaded.
func ReadStats(g *vm.Guest) map[string]string {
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

// WalkTree walks root in the guest via e4diag walk and parses the e4walk manifest.
func WalkTree(g *vm.Guest, root string) (ext4img.Tree, error) {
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
