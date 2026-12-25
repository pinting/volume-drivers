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
)

// Differential tests run a third-party file system suite on an unencrypted baseline volume
// (enc = none) and on the active encryption layer: nothing that passes on the plain disk
// may fail under encryption. What fails on the plain disk has to be known: known/<suite>_<fs>.txt
// lists it, so that a file system's driver can't get worse unnoticed.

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

// checkKnown compares what failed on a plain disk with the list of known failures. The list as it
// would be after this run is left in the work directory.
func checkKnown(c *harness.Ctx, suite string, base Outcomes) {
	name := suite + "_" + c.FS.Name() + ".txt"
	text, err := knownFailures.ReadFile("known/" + name)

	c.Must(err, "the known failures")

	first, rest, _ := strings.Cut(string(text), "\n")
	var atLeast int
	_, err = fmt.Sscanf(first, "tests %d", &atLeast)

	c.Must(err, "known/%s: the number of tests", name)

	known := map[string]bool{}

	for _, l := range strings.Split(strings.TrimSpace(rest), "\n") {
		known[l] = l != ""
	}

	var failing, unknown, better []string

	for k, v := range base {
		switch {
		case !v.OK:
			failing = append(failing, k)

			if !known[k] {
				unknown = append(unknown, fmt.Sprintf("%s: %s %s", k, v.State, report.Head(v.Detail, 300)))
			}
		case known[k]:
			better = append(better, k)
		}
	}

	slices.Sort(failing)
	slices.Sort(unknown)
	slices.Sort(better)

	now := filepath.Join(c.Env.Work, "known_"+name)

	c.Must(os.WriteFile(now, fmt.Appendf(nil, "tests %d\n%s\n", len(base), strings.Join(failing, "\n")), 0o644),
		"writing %s", now)

	if len(better) > 0 {
		c.Logf("%s on plain %s: known to fail, but passed: %s", suite, c.FS.Windows(), strings.Join(better, ", "))
	}

	c.Expect(len(unknown) == 0, "%s: %d tests fail on a plain disk that aren't known to (%s):\n%s",
		suite, len(unknown), now, strings.Join(unknown[:min(40, len(unknown))], "\n"))

	c.Expect(len(base) >= atLeast, "%s: only %d of %d tests ran on a plain disk", suite, len(base), atLeast)
}

// Outcomes maps third-party test names to their outcomes.
type Outcomes map[string]Outcome

func (o Outcomes) listPassing() map[string]bool {
	pass := map[string]bool{}

	for k, v := range o {
		if v.OK {
			pass[k] = true
		}
	}

	return pass
}

// runBaseline runs suite on an unencrypted (enc.None) volume once per run and caches the results.
func runBaseline(c *harness.Ctx, suite string, size int64, run func(v *harness.Volume) Outcomes) Outcomes {
	key := fmt.Sprintf("%s@%s@none", suite, c.FS.Name())

	return c.Cache(key, func() any {
		v := c.NewVolume(harness.VolumeSpec{
			ID:    strings.ToLower(c.Test.ID) + "b",
			Size:  size,
			NVMe:  true, // (QEMU 10.2's USB disks lose a status packet now and then: 20 s each)
			Enc:   enc.None{},
			Label: "BASE",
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
	checkKnown(c, suite, base)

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
