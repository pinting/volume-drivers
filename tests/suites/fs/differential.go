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

// The differential tests run a third-party test suite on a volume without encryption (enc = none),
// and on one with the encryption layer. Anything that passes on the plain disk also has to pass
// with encryption. Failures on the plain disk have to be listed in known/<suite>_<fs>.txt, so that
// we notice if a filesystem's driver gets worse. A number after the name of a test means that it
// only fails on disks with this sector size.

// Outcome is the result of a test in a third-party suite.
type Outcome struct {
	OK     bool
	State  string
	Detail string
}

// knownFailures contains a file for each suite and filesystem. This has a line "tests N" with the minimum number of tests,
// followed by the names of those that fail, either always or sometimes.
//
//go:embed known
var knownFailures embed.FS

// readKnown returns the minimum number of tests in a suite, and which of them are known to fail.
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

// checkKnown compares the failures on a plain disk with the list of known ones. It writes an
// updated version of this list to the work directory, along with the reason for each failure.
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

// Outcomes maps the names of third-party tests to their results.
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

// getSector returns the sector size of the volumes being tested. We use the same for the plain
// disk, as some tests write a single sector, and 4096 bytes don't fit everywhere that 512 do.
func getSector(c *harness.Ctx) int {
	if c.Enc.IsEncrypted() {
		return luks.Default().EncSector()
	}

	return 512
}

// runBaseline runs a suite on a volume without encryption (enc.None). This is only done once per
// run, and the results are cached.
func runBaseline(c *harness.Ctx, suite string, size int64, run func(v *harness.Volume) Outcomes) Outcomes {
	sector := getSector(c)
	key := fmt.Sprintf("%s@%s@none@%d", suite, c.FS.Name(), sector)

	return c.Cache(key, func() any {
		v := c.NewVolume(harness.VolumeSpec{
			ID:         strings.ToLower(c.Test.ID) + "b",
			Size:       size,
			DiskSector: sector,
			NVMe:       true, // USB disks in QEMU 10.2 occasionally lose a status packet, which takes 20 s each time
			Enc:        enc.None{},
			Label:      "BASE",
		})

		res := run(v)

		v.CheckOut()
		v.Done()

		return res
	}).(Outcomes)
}

// runDifferential compares the results of a third-party suite on c.Enc with those on enc.None. If
// c.Enc is enc.None it only checks that the failures are known.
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
