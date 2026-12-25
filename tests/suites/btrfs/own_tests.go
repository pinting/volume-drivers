// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	_ "embed"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"volume-drivers.test/suites/fs"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/enc"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B3",
		Name:   "btrfs-own-tests",
		OnlyFS: "btrfs",
		Run:    ownTests,
		Title:  "WinBtrfs' own test program, all of it; on an encrypted volume, what passes on a plain disk must pass too",
	})
}

// knownOwnFailures lists WinBtrfs' own tests that fail on a plain disk here, each group with the reason: NTFS
// behaviour WinBtrfs doesn't have, or what Windows' I/O manager does before WinBtrfs is asked. B3 fails on any
// other failing test, and says which of these pass now (to be taken off the list). A line ending in "*" is a
// prefix: any test it starts may fail (for a suite whose results change from run to run).
//
//go:embed own_tests_known_failures.txt
var knownOwnFailures string

// ownFailures are the tests on the list, and the prefixes of those that may or may not fail.
type ownFailures struct {
	known    map[string]bool
	prefixes []string
}

func readOwnFailures() (f ownFailures) {
	f.known = map[string]bool{}

	for _, l := range strings.Split(knownOwnFailures, "\n") {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		} else if p, ok := strings.CutSuffix(l, "*"); ok {
			f.prefixes = append(f.prefixes, p)
		} else {
			f.known[l] = true
		}
	}

	return
}

func (f ownFailures) varies(test string) bool {
	return slices.ContainsFunc(f.prefixes, func(p string) bool { return strings.HasPrefix(test, p) })
}

// what btrfs check says is wrong with a tree (an inode's number differs from run to run)
var checkErrorRE = regexp.MustCompile(`errors? [0-9a-f]+, .*`)

// checkInodeRE: an inode btrfs check finds wrong, as "root 5 inode 260 errors 8000, ..."
var checkInodeRE = regexp.MustCompile(`root (\d+) inode (\d+) errors`)

// checkedInodeNames gives the names of (up to 8 of) the inodes btrfs check complains about, from their
// INODE_REF items, to say which of WinBtrfs' tests left them behind.
func checkedInodeNames(img, out string) []string {
	var names []string
	dumps := map[string]string{}

	for _, m := range checkInodeRE.FindAllStringSubmatch(out, 8) {
		root, ino := m[1], m[2]

		if _, ok := dumps[root]; !ok {
			r, err := hostexec.Run(nil, 0, "btrfs", "inspect-internal", "dump-tree", "-t", root, img)

			if err != nil {
				return append(names, err.Error())
			}

			dumps[root] = string(r.Stdout)
		}

		name := "?"
		lines := strings.Split(dumps[root], "\n")

		for i, l := range lines {
			if strings.Contains(l, "key ("+ino+" INODE_REF ") && i+1 < len(lines) {
				if _, n, ok := strings.Cut(lines[i+1], "name: "); ok {
					name = n
				}

				break
			}
		}

		names = append(names, fmt.Sprintf("root %s inode %s %q", root, ino, name))
	}

	return names
}

// ownResults are how WinBtrfs' tests went on one volume.
type ownResults struct {
	tests map[string]string // why each failed, "" if it passed
	check string            // what btrfs check says of the volume afterwards
}

func (r ownResults) passed() (n int) {
	for _, why := range r.tests {
		if why == "" {
			n++
		}
	}

	return
}

func runOwnTests(c *harness.Ctx, id string, layer enc.Layer) (r ownResults) {
	v := c.NewVolume(harness.VolumeSpec{ID: id, Size: 1 << 30, NVMe: true, Enc: layer})
	r.tests = fs.WinBtrfsTests(c, "all", v.Letter+`:\`)

	c.Expect(len(r.tests) > 1000, "only %d of WinBtrfs' tests ran", len(r.tests))
	c.Logf("B3: %s on %s: %d of %d tests pass", id, v.Enc.Name(), r.passed(), len(r.tests))
	v.Eject()

	// the tests leave an inline extent behind that Linux finds too large (a bug of WinBtrfs,
	// on a plain disk as well): the volumes are compared, not required to be perfect
	img := v.ExtractImage()

	defer os.Remove(img)

	ok, out, err := c.FS.Check(img)

	c.Must(err, "checking %s", id)

	r.check = strings.Join(checkErrorRE.FindAllString(out, -1), "; ")

	c.Expect(ok || r.check != "", "%s: btrfs check:\n%s", id, report.Tail(out, 2000))
	c.Logf("B3: %s: btrfs check: %s", id, r.check)

	if r.check != "" {
		c.Logf("B3: %s: the inodes btrfs check finds wrong: %s", id, strings.Join(checkedInodeNames(img, out), "; "))
	}

	v.Done()

	return
}

func ownTests(c *harness.Ctx) {
	plain := c.Cache("btrfs-own-tests", func() any { return runOwnTests(c, "b3p", enc.None{}) }).(ownResults)

	if c.Enc.IsEncrypted() {
		encryptedOwnTests(c, plain)

		return
	}

	list := readOwnFailures()
	var unexpected []string

	for _, k := range slices.Sorted(maps.Keys(plain.tests)) {
		if why := plain.tests[k]; why == "" && list.known[k] {
			c.Logf("B3 passes now (take it off the list of known failures): %s", k)
		} else if why != "" && !list.known[k] && !list.varies(k) {
			unexpected = append(unexpected, k+": "+report.Head(why, 200))
		}
	}

	for k := range list.known {
		if _, ran := plain.tests[k]; !ran {
			c.Logf("B3: %q is on the list of known failures but didn't run", k)
		}
	}

	c.Expect(len(unexpected) == 0, "%d of WinBtrfs' tests fail that aren't known to (%d of %d pass):\n%s", len(unexpected),
		plain.passed(), len(plain.tests), report.Head(strings.Join(unexpected, "\n"), 6000))
}

// encryptedOwnTests expects what passes on a plain disk to pass on an encrypted volume.
func encryptedOwnTests(c *harness.Ctx, plain ownResults) {
	list := readOwnFailures()
	worse := func(got ownResults) map[string]string {
		bad := map[string]string{}

		for k, why := range plain.tests {
			if r, ran := got.tests[k]; why == "" && !list.varies(k) && (!ran || r != "") {
				bad[k] = r
			}
		}

		return bad
	}

	got := runOwnTests(c, "b3e", nil)

	c.Expect(got.check == plain.check || got.check == "", "B3: btrfs check finds other errors under %s: %q; on a plain disk: %q", c.Enc.Name(), got.check, plain.check)

	bad := worse(got)

	if len(bad) > 0 {
		// some of them depend on timing (oplocks being broken, ChangeTime moving on): once more,
		// and what fails both times is worse
		c.Logf("B3: %d tests fail under %s that pass on a plain disk; running them all once more", len(bad), c.Enc.Name())

		again := worse(runOwnTests(c, "b3f", nil))

		maps.DeleteFunc(bad, func(k, _ string) bool { _, still := again[k]; return !still })
	}

	var lines []string

	for _, k := range slices.Sorted(maps.Keys(bad)) {
		lines = append(lines, k+": "+report.Head(bad[k], 200))
	}

	c.Expect(len(lines) == 0, "%d of WinBtrfs' tests pass on a plain disk and fail under %s:\n%s", len(lines), c.Enc.Name(), strings.Join(lines[:min(40, len(lines))], "\n"))
}
