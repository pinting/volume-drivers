// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
)

// Compile-time check that Ext4 implements fs.Driver.
var _ fs.Driver = Ext4{}

var ext4LogProblems = regexp.MustCompile(`(?i)corrupt|bugcheck|assert`)

// Installed checks that the driver runs and passed the tests it makes when it starts.
func (Ext4) Installed(g *vm.Guest) error {
	if st := ReadStats(g); st["self_test_failures"] != "0" {
		return fmt.Errorf("WinExt4 did not start cleanly: %v", st)
	}

	return nil
}

// Cleanup verifies WinExt4 holds no mounted volumes, volume devices, or leaked pool
// allocations once all test disks are unplugged, and scans its debug log for errors.
func (Ext4) Cleanup(g *vm.Guest, expectCorruption bool) (string, []string) {
	st := ReadStats(g)

	if st == nil {
		return "", nil
	}

	idle := func() bool {
		st = ReadStats(g)

		return st["mounted"] == "0" && st["volume_devices"] == "0" && st["pool_allocations"] == "0"
	}

	clean := wait.Until(15*time.Second, 250*time.Millisecond, idle)

	if !clean {
		// Cached file pages of an unplugged volume hold file/volume refs until purged.
		g.PurgeStandbyList()

		clean = wait.Until(15*time.Second, 250*time.Millisecond, idle)
	}

	log := ReadLog(g)
	var problems []string

	if !clean {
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
	if _, err := g.MustRunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $false -ErrorAction SilentlyContinue", disk), 5*time.Minute); err != nil {
		return err
	}

	vol, ok := WaitVolume(g, disk, part, 2*time.Minute)

	if !ok {
		return fmt.Errorf("WinExt4 mounted nothing on disk %d partition %d:\n%s", disk, part, ReadLog(g))
	}

	var moveOut string

	if vol.Letter() != letter {
		var sb strings.Builder

		for _, p := range vol.Paths {
			fmt.Fprintf(&sb, "mountvol %s /D; \"delete %s: rc=$LASTEXITCODE\"\n", strings.TrimSuffix(p, `\`), p)
		}

		fmt.Fprintf(&sb, "mountvol %s: '%s'; \"create %s: rc=$LASTEXITCODE\"\n", letter, vol.GUID, letter)

		r, err := g.RunPS(sb.String(), time.Minute)

		if err != nil {
			return err
		}

		moveOut = r.Stdout
	}

	if err := g.WaitDrive(letter, 30*time.Second); err != nil {
		return fmt.Errorf("%w after moving the letter of disk %d part %d:\n%s\n%s\n%s", err, disk, part, moveOut,
			g.ReadOutput(g.ToolDir+`\e4diag.exe volumes; mountvol | Select-Object -Last 12`, time.Minute), report.Tail(ReadLog(g), 2000))
	}

	return nil
}

// UnmountOwnVolume cleanly locks/dismounts letter:, takes disk offline, and waits until
// WinExt4 tears down the volume device.
func (Ext4) UnmountOwnVolume(g *vm.Guest, disk int, letter string) error {
	return fs.TakeOffline(g, disk, letter)
}
