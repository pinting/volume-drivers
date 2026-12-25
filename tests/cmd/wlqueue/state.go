// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// part is a line of tests/queue.txt.
type part struct {
	name    string
	minutes int
	what    string
	args    []string // of wltest run
}

func (q queue) plan() ([]part, error) {
	b, err := os.ReadFile(filepath.Join(q.root, "tests", "queue.txt"))

	if err != nil {
		return nil, err
	}

	return parsePlan(string(b))
}

func parsePlan(text string) (parts []part, err error) {
	for n, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" || line[0] == '#' {
			continue
		}

		f := strings.Split(line, "|")

		if len(f) != 4 {
			return nil, fmt.Errorf("queue.txt:%d: not name | minutes | what | arguments", n+1)
		}

		p := part{name: strings.TrimSpace(f[0]), what: strings.TrimSpace(f[2]), args: strings.Fields(f[3])}

		if p.minutes, err = strconv.Atoi(strings.TrimSpace(f[1])); err != nil {
			return nil, fmt.Errorf("queue.txt:%d: %w", n+1, err)
		}

		if slices.ContainsFunc(parts, func(o part) bool { return o.name == p.name }) {
			return nil, fmt.Errorf("queue.txt:%d: a second %s", n+1, p.name)
		}

		parts = append(parts, p)
	}

	return parts, nil
}

func (p part) flag(name string) []string {
	if i := slices.Index(p.args, name); i >= 0 && i+1 < len(p.args) {
		return strings.Split(p.args[i+1], ",")
	}

	return nil
}

// drivers returns the submodules a part tests.
func (p part) drivers() (d []string) {
	for flag, names := range map[string][]string{"--enc": {"luks"}, "--fs": {"ext4", "btrfs"}} {
		for _, n := range names {
			if v := p.flag(flag); slices.Contains(v, n) || slices.Contains(v, "all") {
				d = append(d, n)
			}
		}
	}

	slices.Sort(d)

	return d
}

// withSkip returns the arguments with more tests to skip.
func (p part) withSkip(tests []string) []string {
	if len(tests) == 0 {
		return p.args
	}

	args := slices.Clone(p.args)
	more := strings.Join(tests, ",")

	if i := slices.Index(args, "--skip"); i >= 0 {
		args[i+1] += "," + more

		return args
	}

	return append(args, "--skip", more)
}

// result is a test's last result in a log.
type result struct {
	test, status, at string
	seconds          int
	failedAt         string // when it failed last, if it did
}

// (a pass under Driver Verifier has a label: "F1[ext4@luks]+verifier"; LUKS' own tests have no file system: "L1")
var (
	resultRE = regexp.MustCompile(`(?m)^(\d\d:\d\d:\d\d) ===== (\w+(?:\[\S+?\])?)(\+\S+)?: (PASS|FAIL|ERROR) \((\d+) s`)
	startRE  = regexp.MustCompile(`(?m)^(\d\d:\d\d:\d\d) ===== (\w+(?:\[\S+?\])?(?:\+\S+)?): (.*)$`)
)

func parseResults(log string) (results []result) {
	for _, m := range resultRE.FindAllStringSubmatch(log, -1) {
		r := result{test: m[2], status: m[4], at: m[1]}
		r.seconds, _ = strconv.Atoi(m[5])

		if r.status != "PASS" {
			r.failedAt = r.at
		}

		if i := slices.IndexFunc(results, func(o result) bool { return o.test == r.test }); i >= 0 {
			if r.failedAt == "" {
				r.failedAt = results[i].failedAt
			}

			results[i] = r
		} else {
			results = append(results, r)
		}
	}

	return results
}

func (q queue) results(name string) []result {
	b, _ := os.ReadFile(q.path(name + ".log"))

	return parseResults(string(b))
}

func passedTests(results []result) (tests []string) {
	for _, r := range results {
		if r.status == "PASS" {
			tests = append(tests, r.test)
		}
	}

	return tests
}

// testSeconds sums the time of every test in a log, repeated ones too.
func testSeconds(log string) (sum int) {
	for _, m := range resultRE.FindAllStringSubmatch(log, -1) {
		s, _ := strconv.Atoi(m[5])
		sum += s
	}

	return sum
}

// hours adds up the tests of all logs, once each: some are here as copies.
func (q queue) hours() float64 {
	seen := map[string]bool{}
	sum := 0
	_ = filepath.WalkDir(q.logs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".log" {
			return nil
		}

		b, _ := os.ReadFile(p)

		for _, line := range resultRE.FindAllString(string(b), -1) {
			if !seen[line] {
				seen[line] = true
				sum += testSeconds(line)
			}
		}

		return nil
	})

	return float64(sum) / 3600
}
