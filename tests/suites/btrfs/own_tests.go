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

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/enc"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:    "B3",
		Name:  "btrfs-own-tests",
		Run:   testOwnTests,
		Title: "WinBtrfs' own test program, all of it; on an encrypted volume, what passes on a plain disk must pass too",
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

func parseKnownFailures() ownFailures {
	failures := ownFailures{known: map[string]bool{}}

	for line := range strings.Lines(knownOwnFailures) {
		line = strings.TrimSpace(line)

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		prefix, isPrefix := strings.CutSuffix(line, "*")

		if isPrefix {
			failures.prefixes = append(failures.prefixes, prefix)
		} else {
			failures.known[line] = true
		}
	}

	return failures
}

func (f ownFailures) varies(test string) bool {
	return slices.ContainsFunc(f.prefixes, func(prefix string) bool { return strings.HasPrefix(test, prefix) })
}

// what btrfs check says is wrong with a tree (an inode's number differs from run to run)
var checkErrorRE = regexp.MustCompile(`errors? [0-9a-f]+, .*`)

// checkInodeRE: an inode btrfs check finds wrong, as "root 5 inode 260 errors 8000, ..."
var checkInodeRE = regexp.MustCompile(`root (\d+) inode (\d+) errors`)

// findInodeNames gives the names of (up to 8 of) the inodes btrfs check complains about, from their
// INODE_REF items, to say which of WinBtrfs' tests left them behind.
func findInodeNames(img, out string) []string {
	var names []string

	dumps := map[string][]string{}

	for _, found := range checkInodeRE.FindAllStringSubmatch(out, 8) {
		root, inode := found[1], found[2]

		if dumps[root] == nil {
			dump, err := btrfsfs.DumpTree(root, img)

			if err != nil {
				return append(names, err.Error())
			}

			dumps[root] = dump
		}

		names = append(names, fmt.Sprintf("root %s inode %s %q", root, inode, findInodeName(dumps[root], inode)))
	}

	return names
}

func findInodeName(dump []string, inode string) string {
	i := slices.IndexFunc(dump, func(line string) bool { return strings.Contains(line, "key ("+inode+" INODE_REF ") })

	if i < 0 || i+1 >= len(dump) {
		return "?"
	}

	_, name, ok := strings.Cut(dump[i+1], "name: ")

	if !ok {
		return "?"
	}

	return name
}

// ownResults are how WinBtrfs' tests went on one volume.
type ownResults struct {
	tests map[string]string // why each failed, "" if it passed
	check string            // what btrfs check says of the volume afterwards
}

func (r ownResults) countPassed() int {
	count := 0

	for _, why := range r.tests {
		if why == "" {
			count++
		}
	}

	return count
}

func testOwnTests(c *harness.Ctx) {
	plain := c.Cache("btrfs-own-tests", func() any { return runOwnTests(c, "b3p", enc.None{}) }).(ownResults)

	if c.Enc.IsEncrypted() {
		checkEncrypted(c, plain)
	} else {
		checkPlain(c, plain)
	}
}

func runOwnTests(c *harness.Ctx, id string, layer enc.Layer) ownResults {
	v := c.NewVolume(harness.VolumeSpec{
		ID:   id,
		Size: 1 << 30,
		NVMe: true,
		Enc:  layer,
	})

	results := ownResults{tests: fs.RunWinBtrfsTests(c, "all", v.Letter+`:\`)}

	c.Expect(len(results.tests) > 1000, "only %d of WinBtrfs' tests ran", len(results.tests))
	c.Logf("B3: %s on %s: %d of %d tests pass", id, v.Enc.Name(), results.countPassed(), len(results.tests))
	v.Eject()

	results.check = checkAfterOwnTests(c, id, v)

	v.Done()

	return results
}

// checkAfterOwnTests returns what btrfs check finds wrong. The tests leave an inline extent behind that Linux finds too
// large (a bug of WinBtrfs, on a plain disk as well): the volumes are compared, not required to be perfect.
func checkAfterOwnTests(c *harness.Ctx, id string, v *harness.Volume) string {
	img := v.ExtractImage()

	defer os.Remove(img)

	ok, out, err := c.FS.Check(img)

	c.Must(err, "checking %s", id)

	errors := strings.Join(checkErrorRE.FindAllString(out, -1), "; ")

	c.Expect(ok || errors != "", "%s: btrfs check:\n%s", id, report.Tail(out, 2000))
	c.Logf("B3: %s: btrfs check: %s", id, errors)

	if errors != "" {
		c.Logf("B3: %s: the inodes btrfs check finds wrong: %s", id, strings.Join(findInodeNames(img, out), "; "))
	}

	return errors
}

// checkPlain expects no failures but the known ones.
func checkPlain(c *harness.Ctx, plain ownResults) {
	list := parseKnownFailures()

	var unexpected []string

	for _, name := range slices.Sorted(maps.Keys(plain.tests)) {
		why := plain.tests[name]

		if why == "" && list.known[name] {
			c.Logf("B3 passes now (take it off the list of known failures): %s", name)
		}

		if why != "" && !list.known[name] && !list.varies(name) {
			unexpected = append(unexpected, name+": "+report.Head(why, 200))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(list.known)) {
		if _, ran := plain.tests[name]; !ran {
			c.Logf("B3: %q is on the list of known failures but didn't run", name)
		}
	}

	c.Expect(len(unexpected) == 0, "%d of WinBtrfs' tests fail that aren't known to (%d of %d pass):\n%s", len(unexpected),
		plain.countPassed(), len(plain.tests), report.Head(strings.Join(unexpected, "\n"), 6000))
}

// checkEncrypted expects what passes on a plain disk to pass on an encrypted volume.
func checkEncrypted(c *harness.Ctx, plain ownResults) {
	got := runOwnTests(c, "b3e", nil)

	c.Expect(got.check == plain.check || got.check == "",
		"B3: btrfs check finds other errors under %s: %q; on a plain disk: %q", c.Enc.Name(), got.check, plain.check)

	worse := findWorse(plain, got)

	if len(worse) > 0 {
		// some of them depend on timing (oplocks being broken, ChangeTime moving on): once more,
		// and what fails both times is worse
		c.Logf("B3: %d tests fail under %s that pass on a plain disk; running them all once more", len(worse),
			c.Enc.Name())

		again := findWorse(plain, runOwnTests(c, "b3f", nil))

		maps.DeleteFunc(worse, func(name, _ string) bool {
			_, still := again[name]

			return !still
		})
	}

	var lines []string

	for _, name := range slices.Sorted(maps.Keys(worse)) {
		lines = append(lines, name+": "+report.Head(worse[name], 200))
	}

	c.Expect(len(lines) == 0, "%d of WinBtrfs' tests pass on a plain disk and fail under %s:\n%s",
		len(lines), c.Enc.Name(), strings.Join(lines[:min(40, len(lines))], "\n"))
}

// findWorse returns the tests that pass on a plain disk and don't in got, and why, without those that vary.
func findWorse(plain, got ownResults) map[string]string {
	list := parseKnownFailures()
	worse := map[string]string{}

	for name, why := range plain.tests {
		if why != "" || list.varies(name) {
			continue
		}

		if now, ran := got.tests[name]; !ran || now != "" {
			worse[name] = now
		}
	}

	return worse
}
