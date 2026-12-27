// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/targets/luks"
)

// Differential tests run a third-party file system suite on an unencrypted baseline volume
// (enc = none) and on the active encryption layer: nothing that passes on the plain disk
// may fail under encryption. What fails on the plain disk has to be known: known/<suite>_<fs>.txt
// lists it, so that a file system's driver can't get worse unnoticed. A number after a test's name: it's known to
// fail on disks with sectors of that size only.

// Outcome is the result of a single third-party test case.
type Outcome struct {
	OK     bool
	State  string
	Detail string
}

// knownFailures holds a file for each suite and file system: a line "tests N" with the number of
// tests there are at least, then the names of those that fail (or fail now and then).
//
//go:embed known
var knownFailures embed.FS

// readKnown returns how many tests of a suite there are at least, and which of them are known to fail.
func readKnown(c *harness.Ctx, name string, sector int) (int, map[string]bool) {
	text, err := knownFailures.ReadFile("known/" + name)

	c.Must(err, "the known failures")

	first, rest, _ := strings.Cut(string(text), "\n")
	known := map[string]bool{}

	var atLeast int

	_, err = fmt.Sscanf(first, "tests %d", &atLeast)

	c.Must(err, "known/%s: the number of tests", name)

	for line := range strings.Lines(rest) {
		words := strings.Fields(line)

		if len(words) == 1 || len(words) == 2 && words[1] == fmt.Sprint(sector) {
			known[words[0]] = true
		}
	}

	return atLeast, known
}

// checkKnown compares what failed on a plain disk with the list of known failures. The list as it would be after this
// run is left in the work directory, and beside it why each test failed.
func checkKnown(c *harness.Ctx, suite string, sector int, base Outcomes) {
	name := suite + "_" + c.FS.Name() + ".txt"
	atLeast, known := readKnown(c, name, sector)
	failing := base.listFailing()

	var reasons, unknown, better []string

	for _, test := range failing {
		reason := fmt.Sprintf("%s: %s %s", test, base[test].State, report.Head(base[test].Detail, 900))
		reasons = append(reasons, reason)

		if !known[test] {
			unknown = append(unknown, reason)
		}
	}

	for test := range known {
		if base[test].OK {
			better = append(better, test)
		}
	}

	slices.Sort(better)

	list := filepath.Join(c.Env.Work, "known_"+name)
	text := fmt.Sprintf("tests %d\n%s\n", len(base), strings.Join(failing, "\n"))

	c.Must(os.WriteFile(list, []byte(text), 0o644), "writing %s", list)

	why := filepath.Join(c.Env.Work, "failed_"+name)

	c.Must(os.WriteFile(why, []byte(strings.Join(reasons, "\n")+"\n"), 0o644), "writing %s", why)

	if len(better) > 0 {
		c.Logf("%s on plain %s: known to fail, but passed: %s", suite, c.FS.Windows(), strings.Join(better, ", "))
	}

	c.Expect(len(unknown) == 0, "%s: %d tests fail on a plain disk that aren't known to (%s):\n%s",
		suite, len(unknown), list, strings.Join(unknown[:min(40, len(unknown))], "\n"))

	c.Expect(len(base) >= atLeast, "%s: only %d of %d tests ran on a plain disk", suite, len(base), atLeast)
}

// Outcomes maps third-party test names to their outcomes.
type Outcomes map[string]Outcome

func (o Outcomes) listFailing() []string {
	var failing []string

	for test, outcome := range o {
		if !outcome.OK {
			failing = append(failing, test)
		}
	}

	slices.Sort(failing)

	return failing
}

func (o Outcomes) listPassing() map[string]bool {
	pass := map[string]bool{}

	for k, v := range o {
		if v.OK {
			pass[k] = true
		}
	}

	return pass
}

// getSector returns the sector size of the volumes under test. The baseline's disk has the same: some tests write a
// sector, and one of 4096 bytes doesn't fit wherever one of 512 does.
func getSector(c *harness.Ctx) int {
	if c.Enc.IsEncrypted() {
		return luks.Default().EncSector()
	}

	return 512
}

// runBaseline runs suite on an unencrypted (enc.None) volume once per run and caches the results.
func runBaseline(c *harness.Ctx, suite string, size int64, run func(v *harness.Volume) Outcomes) Outcomes {
	sector := getSector(c)
	key := fmt.Sprintf("%s@%s@none@%d", suite, c.FS.Name(), sector)

	return c.Cache(key, func() any {
		v := c.NewVolume(harness.VolumeSpec{
			ID:         strings.ToLower(c.Test.ID) + "b",
			Size:       size,
			DiskSector: sector,
			NVMe:       true, // (QEMU 10.2's USB disks lose a status packet now and then: 20 s each)
			Enc:        enc.None{},
			Label:      "BASE",
		})

		res := run(v)

		v.CheckOut()
		v.Done()

		return res
	}).(Outcomes)
}

// runDifferential compares third-party suite outcomes on c.Enc against the enc.None baseline.
// On enc.None there is only the baseline, whose failures have to be known ones.
func runDifferential(c *harness.Ctx, suite string, size int64, run func(v *harness.Volume) Outcomes) []string {
	base := runBaseline(c, suite, size, run)
	basePass := base.listPassing()

	c.Logf("%s on plain %s: %d tests, %d pass", suite, c.FS.Windows(), len(base), len(basePass))
	checkKnown(c, suite, getSector(c), base)

	if !c.Enc.IsEncrypted() {
		return nil
	}

	v := c.NewVolume(harness.VolumeSpec{
		ID:    strings.ToLower(c.Test.ID) + "e",
		Size:  size,
		NVMe:  true,
		Label: strings.ToUpper(c.Enc.Name()),
	})

	actual := run(v)

	var regressions []string
	onlyEncrypted := 0

	for k := range basePass {
		if !actual[k].OK {
			m := actual[k]

			if m.State == "" {
				m.State = "missing"
			}

			regressions = append(regressions, fmt.Sprintf("%s %s: plain passes, %s %s %s",
				suite, k, c.Enc.Name(), m.State, report.Head(m.Detail, 300)))
		}
	}

	for k, m := range actual {
		if m.OK && !basePass[k] {
			onlyEncrypted++
		}
	}

	slices.Sort(regressions)
	c.Logf("%s: %d tests; plain %s passes %d, %s %d; plain-only: %d, %s-only: %d",
		suite, len(base), c.FS.Windows(), len(basePass), c.Enc.Name(), len(actual.listPassing()),
		len(regressions), c.Enc.Name(), onlyEncrypted)

	v.Finish()

	return regressions
}
