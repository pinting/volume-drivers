// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:      "F14",
		Name:    "ifstest",
		Run:     testIfsTest,
		Reboots: true,
		Title:   "Microsoft HLK IfsTest (every group, storage-logo settings), differential against plain disk; chkdsk and host checker consistent",
	})
}

const (
	ifsGuest    = `C:\ifstest`
	ifsArgs     = "/N 23456789AB /T /m /E -R /j /r C: -d %s /u ifstest /U *rw53w52"
	ifsStall    = 15 * time.Minute
	ifsRestarts = 3
)

var ifsDevices = map[string]string{
	"ntfs":  `\Ntfs`,
	"exfat": `\exfat`,
	"ext4":  `\Device\WinExt4`,
	"btrfs": `\Btrfs`,
}

// ifsHangs lists the tests that always hang on one of Windows' own filesystems, including on a
// plain disk. We leave these out from the start, as each of them would take as long as ifsStall.
var ifsHangs = map[string][]string{
	"exfat": {"ChangeNotification:NotificationSecurityTest"},
}

//go:embed ifstest.ps1
var ifsScript string

func testIfsTest(c *harness.Ctx) {
	kit := c.FetchSuite("fetch-ifstest.sh", "ifstest/kit/ntlog.dll")

	c.Must(c.Guest.PushTree(filepath.Dir(kit), ifsGuest), "pushing IfsTest kit")

	// Set up the test user, the group, the privileges, and case-sensitive names for kernel objects,
	// which needs a reboot.
	c.MustRunPS(harness.RenderPS(`
Set-Location '{{dir}}'
& .\ifscfg.exe
`, map[string]string{"dir": ifsGuest}), 5*time.Minute)

	c.Must(c.VM.Reboot(), "rebooting for IfsTest setup")

	regressions := runDifferential(c, "ifstest", 2*GiB, func(v *harness.Volume) Outcomes {
		return runIfsTest(c, v, ifsDevices[c.FS.Name()])
	})

	c.Expect(len(regressions) == 0, "IfsTest tests passing on plain disk fail under %s (logs in %s):\n%s",
		c.Enc.Name(), c.Work, strings.Join(regressions[:min(40, len(regressions))], "\n"))
}

// runIfsTest runs all of IfsTest on a volume. If a test hangs it's left out and the tests are run
// again on a new volume. On exFAT the deletions of an IfsTest that was killed can stay pending, and
// then no group can create its directory again.
func runIfsTest(c *harness.Ctx, v *harness.Volume, device string) Outcomes {
	started := time.Now()

	hung := slices.Clone(ifsHangs[c.FS.Name()])
	restarts := 0

	outcomes, stalled := runIfsTestWithout(c, v, device, hung)

	for stalled != "" && restarts < ifsRestarts {
		restarts++

		c.Logf("ifstest on %s:: %s stalled for %s; restarting without it", v.Letter, stalled, ifsStall)

		v.Replace()

		hung = append(hung, stalled)
		outcomes, stalled = runIfsTestWithout(c, v, device, hung)
	}

	c.Expect(stalled == "", "ifstest on %s: %s stalled, after %s", v.Letter, stalled, strings.Join(hung, ", "))

	for _, test := range hung {
		outcomes[test] = Outcome{State: "HUNG", Detail: fmt.Sprintf("no progress for %s, now or in earlier runs", ifsStall)}
	}

	counts := map[string]int{}

	for _, outcome := range outcomes {
		counts[outcome.State]++
	}

	c.Logf("ifstest on %s (%s:): %d tests in %.0f s: PASS %d, WARN %d, BLOCK %d, FAIL %d, HUNG %d",
		v.Enc.Name(), v.Letter, len(outcomes), time.Since(started).Seconds(),
		counts["PASS"], counts["WARN"], counts["BLOCK"], counts["FAIL"], counts["HUNG"])

	return outcomes
}

// runIfsTestWithout runs all tests except for those in the list ("Group:Test"). It returns the
// results, and the test that hung if there was one.
func runIfsTestWithout(c *harness.Ctx, v *harness.Volume, device string, excluded []string) (Outcomes, string) {
	var options []string

	for _, test := range excluded {
		_, name, _ := strings.Cut(test, ":")
		options = append(options, "-t", name)
	}

	tag := strings.ToLower(c.Test.ID) + "_" + v.Enc.Name()
	result := c.RunPS(harness.RenderPS(ifsScript, map[string]string{
		"dir":      ifsGuest,
		"tag":      tag,
		"letter":   v.Letter,
		"args":     fmt.Sprintf(ifsArgs, device),
		"excl":     strings.Join(options, " "),
		"stallmin": fmt.Sprint(int(ifsStall.Minutes())),
		"ms":       fmt.Sprint((3 * time.Hour).Milliseconds()),
	}), 3*time.Hour+10*time.Minute)

	log := c.ReadText(ifsGuest + `\` + tag + ".log")

	c.Must(os.WriteFile(c.Path(fmt.Sprintf("%s_ifstest%d.log", tag, len(excluded))), []byte(log), 0o644),
		"keeping IfsTest's log")

	if strings.Contains(result.Stdout, "IFSTEST STALLED") {
		last := findLastStarted(log)

		c.Expect(last != "", "ifstest on %s: stalled before starting any test", v.Letter)

		return parseIfsTest(log), last
	}

	c.Expect(strings.Contains(result.Stdout, "IFSTEST EXIT"), "ifstest on %s: did not finish: %s %s",
		v.Letter, result.Stdout, report.Head(result.Stderr, 500))

	return parseIfsTest(log), ""
}
