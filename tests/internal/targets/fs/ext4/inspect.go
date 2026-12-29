// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

// Volume is a mounted volume as printed by WinExt4's tool e4diag.
type Volume struct {
	GUID   string   // \\?\Volume{...}\
	Disk   int      // backing disk number (-1 if unknown)
	Part   int      // partition number, or 0 if the volume is the whole disk
	Paths  []string // drive letters (X:\) and mount points
	Serial string
	Label  string
}

// Letter returns the volume's first drive letter, or "" if it hasn't got one.
func (v Volume) Letter() string {
	for _, path := range v.Paths {
		if len(path) == 3 && path[1] == ':' {
			return path[:1]
		}
	}

	return ""
}

var volumeLine = regexp.MustCompile(`^VOL (\S+) disk=(-?\d+) part=(-?\d+) paths=(\S*) serial=(\S+) label=(.*)$`)

// ListVolumes returns all volumes mounted by WinExt4.
func ListVolumes(g *vm.Guest) ([]Volume, error) {
	r, err := g.RunPS(g.ToolDir+`\e4diag.exe volumes`, time.Minute)

	if err != nil {
		return nil, err
	}

	var volumes []Volume

	for _, line := range strings.Split(r.Stdout, "\n") {
		found := volumeLine.FindStringSubmatch(strings.TrimRight(line, "\r"))

		if found == nil {
			continue
		}

		disk, _ := strconv.Atoi(found[2])
		part, _ := strconv.Atoi(found[3])

		volumes = append(volumes, Volume{
			GUID:   found[1],
			Disk:   disk,
			Part:   part,
			Paths:  strings.FieldsFunc(found[4], func(r rune) bool { return r == '|' }),
			Serial: found[5],
			Label:  found[6],
		})
	}

	return volumes, nil
}

// WaitVolume waits until WinExt4 has mounted this partition.
func WaitVolume(g *vm.Guest, disk, part int, timeout time.Duration) (Volume, bool) {
	return waitFor(g, timeout, func(volume Volume) bool { return volume.Disk == disk && volume.Part == part })
}

// WaitLetter waits until a volume mounted by WinExt4 on this disk has a drive letter. It returns
// this, or "" if it takes too long.
func WaitLetter(g *vm.Guest, disk int, timeout time.Duration) string {
	volume, _ := waitFor(g, timeout, func(volume Volume) bool { return volume.Disk == disk && volume.Letter() != "" })

	return volume.Letter()
}

func waitFor(g *vm.Guest, timeout time.Duration, isWanted func(Volume) bool) (Volume, bool) {
	var found []Volume

	wait.Until(timeout, time.Second, func() bool {
		volumes, _ := ListVolumes(g) // ignore errors, as it might work the next time
		found = slices.DeleteFunc(volumes, func(volume Volume) bool { return !isWanted(volume) })

		return len(found) > 0
	})

	if len(found) == 0 {
		return Volume{}, false
	}

	return found[0], true
}

// ReadLog returns WinExt4's log from kernel memory, and clears it.
func ReadLog(g *vm.Guest) string {
	r, err := g.RunPS(g.ToolDir+`\e4diag.exe log`, time.Minute)

	if err != nil {
		return "(couldn't read WinExt4 log: " + err.Error() + ")"
	}

	return r.Stdout
}

// ReadStats returns WinExt4's counters for diagnostics, or nil if the driver isn't loaded.
func ReadStats(g *vm.Guest) map[string]string {
	code, out, err := g.Run(g.ToolDir+`\e4diag.exe stats`, time.Minute)

	if err != nil || code != 0 {
		return nil
	}

	stats := map[string]string{}

	for _, line := range strings.Split(out, "\n") {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			stats[name] = value
		}
	}

	return stats
}

// ReadGuestTree runs e4diag walk on a directory in the guest, and parses the output, which has the
// same format as that of e4walk.
func ReadGuestTree(g *vm.Guest, root string) (ext4img.Tree, error) {
	file := g.ToolDir + `\walk.txt`
	command := fmt.Sprintf(`cmd /c "%s\e4diag.exe walk %s > %s 2> %[3]s.err"; Get-Content -Raw %[3]s.err`, g.ToolDir, root, file)
	code, out, err := g.Run(command, time.Hour)

	if err != nil {
		return nil, err
	}

	if code != 0 {
		return nil, fmt.Errorf("e4diag walk %s (%d): %s", root, code, out)
	}

	manifest, err := g.Fetch(file)

	if err != nil {
		return nil, fmt.Errorf("failed to fetch the walk of %s: %w", root, err)
	}

	return ext4img.ParseManifest(string(manifest))
}
