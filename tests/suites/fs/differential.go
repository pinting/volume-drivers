// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/internal/harness"
)

// Differential tests run a third-party file system suite on an unencrypted baseline volume
// (enc = none) and on the active encryption layer: nothing that passes on the plain disk
// may fail under encryption. When running on enc = none itself, the test produces and
// sanity-checks the baseline (including host fsck verification).

// Outcome is the result of a single third-party test case.
type Outcome struct {
	OK     bool
	State  string
	Detail string
}

// Outcomes maps third-party test names to their outcomes.
type Outcomes map[string]Outcome

func (o Outcomes) passing() map[string]bool {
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
		c.ExpectChkdsk(v.Letter)
		v.Unmount()
		v.Unplug()
		v.HostCheck()
		os.Remove(v.Image)
		return res
	}).(Outcomes)
}

// differential compares third-party suite outcomes on c.Enc against the enc.None baseline.
// On enc.None it logs failing baseline tests and validates the minimum pass threshold.
func differential(c *harness.Ctx, suite string, size int64, minPass int, run func(v *harness.Volume) Outcomes) []string {
	base := runBaseline(c, suite, size, run)
	basePass := base.passing()

	var failing []string
	for k, v := range base {
		if !v.OK {
			failing = append(failing, k)
		}
	}
	sort.Strings(failing)

	if !c.Enc.Encrypted() {
		for _, k := range failing {
			c.Logf("%s %s fails on plain disk (not compared): %s", suite, k, head(base[k].Detail, 200))
		}
		c.Expect(len(basePass) >= minPass, "%s: only %d tests pass on plain disk (minimum %d)", suite, len(basePass), minPass)
		c.Logf("%s on plain %s: %d tests, %d pass", suite, c.FS.Windows(), len(base), len(basePass))
		return nil
	}

	c.Expect(len(basePass) >= minPass, "%s: only %d tests pass on plain disk (minimum %d)", suite, len(basePass), minPass)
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
				suite, k, c.Enc.Name(), m.State, head(m.Detail, 300)))
		}
	}
	for k, m := range actual {
		if m.OK && !basePass[k] {
			onlyEncrypted++
		}
	}
	sort.Strings(regressions)
	c.Logf("%s: %d tests; plain %s passes %d, %s %d; plain-only: %d, %s-only: %d",
		suite, len(base), c.FS.Windows(), len(basePass), c.Enc.Name(), len(actual.passing()),
		len(regressions), c.Enc.Name(), onlyEncrypted)

	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.HostCheck()
	v.Done()
	return regressions
}

func head(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func minPass(c *harness.Ctx, ntfsMin int) int {
	if c.FS.Name() == "ntfs" {
		return ntfsMin
	}
	return 1
}
