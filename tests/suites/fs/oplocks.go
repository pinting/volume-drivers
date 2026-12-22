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
		Run:  oplocks,
		Title: "every kind of oplock against every kind of access by others (WinBtrfs' own test program): what passes on Windows' " +
			"system disk passes on the volume",
	})
}

var ownResultRE = regexp.MustCompile(`^(.*), (PASS|FAIL)(?: \((.*)\))?$`)

// WinBtrfsTests runs a test (or "all") of WinBtrfs' own test program, which works on any file system, in a
// directory of the guest's. It returns the results by "group: test" (with a number, for tests of the same
// name): "" for a pass.
func WinBtrfsTests(c *harness.Ctx, test, dir string) map[string]string {
	c.Push(filepath.Join(c.Root, "build", "btrfs", "test.exe")) // (run make build)
	out := c.PS(fmt.Sprintf(`cmd /c "%s %s %s 2>&1"; "OWN_RC=$LASTEXITCODE"`, c.Tool("test.exe"), test, dir), 40*time.Minute).Stdout
	c.Expect(strings.Contains(out, "OWN_RC=0"), "WinBtrfs' test program (%s) didn't finish in %s:\n%s", test, dir, report.Tail(out, 2000))
	res := map[string]string{}
	seen := map[string]int{}
	group := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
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

// noOplocksOnDirs: our drivers grant none on directories, as Windows before 8. (Without one, SMB's clients
// don't cache a directory's listing for longer than some seconds.) The program skips what follows such a check.
var noOplocksOnDirs = map[string]string{
	"oplock_r: Get read oplock #12":        "FAIL STATUS_INVALID_PARAMETER",
	"oplock_rh: Get read-handle oplock #7": "FAIL STATUS_INVALID_PARAMETER",
}

// oplockRuns: how often a kind's tests are run until each has passed once. The program answers a break in a
// thread of its own and doesn't wait for it before it asks for the next oplock, which is then refused: on NTFS
// in 1 of 60 runs, on a faster file system more often.
const oplockRuns = 6

func oplocks(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f35", Size: 256 * MiB, NVMe: fsxOnNVMe(c)})
	const ref = `C:\opt\oplocks`
	c.Defer(func() { c.PS("Remove-Item -Recurse -Force "+ref, time.Minute) })

	// run returns what failed in every run of a kind's tests, and how many tests there are
	run := func(root, kind string) (failed map[string]string, total int) {
		for i := range oplockRuns {
			dir := fmt.Sprintf(`%s\%s%d`, root, kind, i) // (the program's own directory is named after the second)
			c.MustPS(fmt.Sprintf("New-Item -ItemType Directory -Force '%s' | Out-Null", dir), time.Minute)
			res := WinBtrfsTests(c, "oplock_"+kind, dir)
			total = max(total, len(res))
			again := map[string]string{}
			for t, r := range res {
				if _, before := failed[t]; r != "" && (i == 0 || before) {
					again[t] = r
				}
			}
			if failed = again; len(failed) == 0 {
				break
			}
		}
		return
	}

	var worse []string
	total := 0
	for _, kind := range []string{"i", "ii", "batch", "filter", "r", "rw", "rh", "rwh", "share"} {
		onNTFS, _ := run(ref, kind)
		failed, n := run(v.Letter+":", kind)
		total += n
		for t, r := range failed {
			if _, ntfsToo := onNTFS[t]; !ntfsToo && (v.FS.Name() == "ntfs" || noOplocksOnDirs[t] != r) {
				worse = append(worse, t+": "+r)
			}
		}
	}
	slices.Sort(worse)
	c.Logf("F35: %d tests, %d fail that pass on C:", total, len(worse))
	c.Expect(total > 700, "F35: only %d results", total)
	c.Expect(len(worse) == 0, "F35: %d tests pass on C:, but not here:\n%s", len(worse), strings.Join(worse, "\n"))
	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.HostCheck()
	v.Done()
}
