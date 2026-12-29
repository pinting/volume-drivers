// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F35",
		Name: "oplocks",
		Run:  testOplocks,
		Title: "every kind of oplock against every kind of access by others (WinBtrfs' own test program): what passes on Windows' " +
			"system disk passes on the volume",
	})
}

var ownResultRE = regexp.MustCompile(`^(.*), (PASS|FAIL)(?: \((.*)\))?$`)

// RunWinBtrfsTests runs one of WinBtrfs' own tests (or "all") in a directory in the guest. The test
// program works with any filesystem. This returns the results by "group: test", with a number added
// if there are several with the same name. The result is "" if the test has passed.
func RunWinBtrfsTests(c *harness.Ctx, test, dir string) map[string]string {
	c.Push(filepath.Join(c.Root, "btrfs", "build", "Release", "tools", "test.exe")) // created by make build

	rc, out := c.Run(fmt.Sprintf(`cmd /c "%s %s %s 2>&1"`, c.Tool("test.exe"), test, dir), 40*time.Minute)

	if rc != 0 {
		c.Fatalf("WinBtrfs' test program (%s) didn't finish in %s (%d):\n%s\n%s",
			test, dir, rc, report.Tail(out, 2000), describeProgramCrash(c))
	}

	res := map[string]string{}
	seen := map[string]int{}
	group := ""

	for _, l := range strings.Split(out, "\n") {
		if g, ok := strings.CutPrefix(l, "Running test "); ok {
			group = g
		}

		if m := ownResultRE.FindStringSubmatch(l); m != nil {
			key := group + ": " + m[1]
			seen[key]++

			if n := seen[key]; n > 1 {
				key += fmt.Sprintf(" #%d", n)
			}

			res[key] = ""

			if m[2] == "FAIL" {
				res[key] = "FAIL " + m[3]
			}
		}
	}

	return res
}

// describeProgramCrash returns what Windows has logged for the last program that crashed, i.e. the
// module and the offset in it.
func describeProgramCrash(c *harness.Ctx) string {
	return c.RunPS("Get-WinEvent -MaxEvents 1 -FilterHashtable @{LogName='Application'; ProviderName='Application Error'} "+
		"| ForEach-Object { $_.TimeCreated; $_.Message }", time.Minute).Stdout
}

// noOplocksOnDirs is for our own drivers, which don't grant oplocks on directories, like Windows
// before version 8. The only consequence is that SMB clients don't cache directory listings for
// more than a few seconds. If one of these checks fails the program skips the ones after it.
var noOplocksOnDirs = map[string]string{
	"oplock_r: Get read oplock #12":        "FAIL STATUS_INVALID_PARAMETER",
	"oplock_rh: Get read-handle oplock #7": "FAIL STATUS_INVALID_PARAMETER",
}

// notOnExFAT lists what Windows' exFAT doesn't support, including on a plain disk, for all types of
// tests: hard links, zeroing a range and FILE_RESERVE_OPFILTER.
var notOnExFAT = map[string]string{
	"Create hardlink": "FAIL STATUS_INVALID_DEVICE_REQUEST",
	"Set zero data":   "FAIL STATUS_INVALID_DEVICE_REQUEST",
	"Try to open second handle with FILE_RESERVE_OPFILTER": "FAIL Status was STATUS_SUCCESS, expected STATUS_OPLOCK_NOT_GRANTED",
}

// notZeroedOnExFAT lists the checks after zeroing a range. As this wrote nothing, there was no need
// to break an oplock.
var notZeroedOnExFAT = map[string]string{
	"oplock_ii: Check oplock broken #10": "FAIL Oplock is not broken",
	"oplock_r: Check oplock broken #9":   "FAIL Oplock is not broken",
}

// isKnown returns whether this is a known failure for the filesystem.
func isKnown(c *harness.Ctx, test, result string) bool {
	if c.FS.Name() == "exfat" {
		_, name, _ := strings.Cut(test, ": ")

		if notOnExFAT[name] == result || notZeroedOnExFAT[test] == result {
			return true
		}
	}

	return c.FS.Name() != "ntfs" && noOplocksOnDirs[test] == result
}

// oplockRuns is the maximum number of times that the tests of a type are run until each of them has
// passed once. The program acknowledges a break in a separate thread, and doesn't wait for this
// before requesting the next oplock, which is then refused. This has happened up to 4 times in a
// row on NTFS and 6 times on Btrfs.
const oplockRuns = 25

func testOplocks(c *harness.Ctx) {
	const reference = `C:\opt\oplocks`

	v := c.NewVolume(harness.VolumeSpec{ID: "f35", Size: 256 * MiB, NVMe: canUseNVMe(c)})

	c.Defer(func() { c.RunPS("Remove-Item -Recurse -Force "+reference, time.Minute) })

	var worse []string
	total := 0

	for _, kind := range []string{"i", "ii", "batch", "filter", "r", "rw", "rh", "rwh", "share"} {
		onNTFS, _ := runOplocks(c, reference, kind)
		failed, count := runOplocks(c, v.Letter+":", kind)
		total += count

		for test, result := range failed {
			if _, onNTFSToo := onNTFS[test]; !onNTFSToo && !isKnown(c, test, result) {
				worse = append(worse, test+": "+result)
			}
		}
	}

	slices.Sort(worse)
	c.Logf("F35: %d tests, %d fail that pass on C:", total, len(worse))
	c.Expect(total > 700, "F35: only %d results", total)
	c.Expect(len(worse) == 0, "F35: %d tests pass on C:, but not here:\n%s", len(worse), strings.Join(worse, "\n"))
	v.Finish()
}

// runOplocks returns the tests that have failed in every run, and the total number of tests.
func runOplocks(c *harness.Ctx, root, kind string) (map[string]string, int) {
	var failed map[string]string

	total := 0

	for i := range oplockRuns {
		dir := fmt.Sprintf(`%s\%s%d`, root, kind, i) // the program names its own directory after the current second

		c.MustRunPS(fmt.Sprintf("New-Item -ItemType Directory -Force '%s' | Out-Null", dir), time.Minute)

		results := RunWinBtrfsTests(c, "oplock_"+kind, dir)
		total = max(total, len(results))
		again := map[string]string{}

		for test, result := range results {
			if _, before := failed[test]; result != "" && (i == 0 || before) {
				again[test] = result
			}
		}

		failed = again

		open := 0

		for test, result := range failed {
			if !isKnown(c, test, result) {
				open++
			}
		}

		if open == 0 {
			break
		}

		c.Logf("F35: oplock_%s in %s, run %d: %d tests haven't passed yet", kind, root, i+1, open)
	}

	return failed, total
}
