// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
)

// Compile-time check that Ext4 implements fs.Driver.
var _ fs.Driver = Ext4{}

var (
	ext4LogProblems = regexp.MustCompile(`(?i)corrupt|bugcheck|assert`)

	// the part in brackets is the reason why the driver has made a volume read-only
	ext4GivenUp = regexp.MustCompile(`failed \((.*)\): the volume is read-only from now on`)
)

// CheckInstalled checks that the driver is running and has passed the tests that it does when
// starting.
func (Ext4) CheckInstalled(g *vm.Guest) error {
	stats := ReadStats(g)

	if stats["self_test_failures"] != "0" {
		return fmt.Errorf("WinExt4 did not start cleanly: %v", stats)
	}

	return nil
}

// Cleanup checks that WinExt4 has no mounted volumes, volume devices or leaked pool memory after
// all test disks have been unplugged, and looks for errors in its log.
func (Ext4) Cleanup(g *vm.Guest, expectCorruption bool) (string, []string) {
	stats := ReadStats(g)

	if stats == nil {
		return "", nil
	}

	isIdle := func() bool {
		stats = ReadStats(g)

		return stats["mounted"] == "0" && stats["volume_devices"] == "0" && stats["pool_allocations"] == "0"
	}

	clean := wait.Until(15*time.Second, 250*time.Millisecond, isIdle)

	if !clean {
		// Cached pages of files on an unplugged volume keep references to the file and the volume until
		// they're purged.
		g.PurgeStandbyList()

		clean = wait.Until(15*time.Second, 250*time.Millisecond, isIdle)
	}

	var problems []string

	if !clean {
		problems = append(problems, fmt.Sprintf(
			"WinExt4 leaked resources after disks were unplugged: %s mounted, %s volume devices, %s pool allocations (%s bytes)",
			stats["mounted"], stats["volume_devices"], stats["pool_allocations"], stats["pool_bytes"],
		))
	}

	log := ReadLog(g)

	if !expectCorruption {
		problems = append(problems, findLogProblems(log)...)
	}

	return "--- winext4 ---\n" + log, problems
}

func findLogProblems(log string) []string {
	var problems []string

	for _, line := range strings.Split(log, "\n") {
		// tests cause these by removing the disk, making memory allocations fail, or using the disk
		// elsewhere, but any other reason is the driver's fault
		givenUp := ext4GivenUp.FindStringSubmatch(line)
		isOwnFault := givenUp != nil && !slices.Contains([]string{"I/O error", "out of memory", "busy"}, givenUp[1])

		if isOwnFault || ext4LogProblems.MatchString(line) {
			problems = append(problems, "WinExt4 log: "+strings.TrimSpace(line))
		}
	}

	return problems
}

// MountOwnVolume brings the disk online, waits for WinExt4's volume provider to mount the
// partition, and changes its drive letter to letter.
func (Ext4) MountOwnVolume(g *vm.Guest, disk, part int, letter string) error {
	online := fmt.Sprintf("Set-Disk -Number %d -IsOffline $false -ErrorAction SilentlyContinue", disk)

	if _, err := g.MustRunPS(online, 5*time.Minute); err != nil {
		return err
	}

	volume, ok := WaitVolume(g, disk, part, 2*time.Minute)

	if !ok {
		return fmt.Errorf("WinExt4 mounted nothing on disk %d partition %d:\n%s", disk, part, ReadLog(g))
	}

	moved := ""

	if volume.Letter() != letter {
		out, err := moveLetter(g, volume, letter)

		if err != nil {
			return err
		}

		moved = out
	}

	if err := g.WaitDrive(letter, 30*time.Second); err != nil {
		volumes := g.ReadOutput(g.ToolDir+`\e4diag.exe volumes; mountvol | Select-Object -Last 12`, time.Minute)

		return fmt.Errorf("%w after moving the letter of disk %d part %d:\n%s\n%s\n%s",
			err, disk, part, moved, volumes, report.Tail(ReadLog(g), 2000))
	}

	return nil
}

// moveLetter removes a volume's drive letters and mount points and assigns this letter instead. It
// returns the output of mountvol.
func moveLetter(g *vm.Guest, volume Volume, letter string) (string, error) {
	var script strings.Builder

	for _, path := range volume.Paths {
		fmt.Fprintf(&script, "mountvol %s /D; \"delete %s: rc=$LASTEXITCODE\"\n", strings.TrimSuffix(path, `\`), path)
	}

	fmt.Fprintf(&script, "mountvol %s: '%s'; \"create %s: rc=$LASTEXITCODE\"\n", letter, volume.GUID, letter)

	r, err := g.RunPS(script.String(), time.Minute)

	return r.Stdout, err
}

// UnmountOwnVolume locks and dismounts the volume normally, takes the disk offline, and waits until
// WinExt4 has removed the volume device.
func (Ext4) UnmountOwnVolume(g *vm.Guest, disk int, letter string) error {
	return fs.TakeOffline(g, disk, letter)
}
