// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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

func head(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// writeState writes STATE.txt.
func (q queue) writeState() error {
	parts, err := q.plan()
	if err != nil {
		return err
	}
	b, _ := os.ReadFile(q.path("current"))
	current := string(b)
	now := time.Now().UTC()
	running := q.pid() != 0

	var o strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&o, format+"\n", args...) }
	p("STATE.txt: how the tests are progressing. Written by build/wlqueue every 30 seconds; don't edit.")
	p("Updated: %s. If that is more than 2 minutes ago, it has stopped: build/wlqueue start.", now.Format("2006-01-02 15:04:05 UTC"))

	// what whoever continues must know first: the goal, the rules, what's next
	if text, err := os.ReadFile(q.path("handover.txt")); err == nil {
		p("\n%s", strings.TrimSpace(string(text)))
	}

	var rows, failed, again []string
	left := 0
	for _, pt := range parts {
		results := q.results(pt.name)
		pass, fail, seconds := 0, 0, 0
		for _, r := range results {
			seconds += r.seconds
			if r.status == "PASS" {
				pass++
				if r.failedAt != "" {
					again = append(again, fmt.Sprintf("  %s: %s: failed at %s, passed at %s", pt.name, r.test, r.failedAt, r.at))
				}
				continue
			}
			fail++
			failed = append(failed, fmt.Sprintf("  %s: %s: %s at %s   (grep -A30 '%s.*: %s' build/logs/%s.log)",
				pt.name, r.test, r.status, r.at, strings.NewReplacer("[", `\[`, "]", `\]`).Replace(r.test), r.status, pt.name))
		}
		status := "waiting"
		switch {
		case q.passed(pt):
			status = "PASSED"
		case running && pt.name == current:
			status = "RUNNING"
		case fail > 0:
			status = "FAILED"
		case len(results) > 0:
			status = "STOPPED HALFWAY"
		}
		if status != "PASSED" && status != "FAILED" {
			left += max(pt.minutes-seconds/60, 5)
		}
		rows = append(rows, fmt.Sprintf("  %-16s %-20s %3d passed %2d failed  ~%2d min  %s", status, pt.name, pass, fail, pt.minutes, pt.what))
	}

	p("\nNOW")
	switch log, _ := os.ReadFile(q.path(current + ".log")); {
	case !running:
		p("  No test is running.")
	case current == "":
		p("  Between two parts.")
	default:
		if m := startRE.FindAllStringSubmatch(string(log), -1); m != nil {
			last := m[len(m)-1]
			p("  Part %s, test %s, since %s UTC:\n    %s", current, last[2], last[1], head(last[3], 150))
		}
		lines := strings.Split(strings.TrimSpace(string(log)), "\n")
		p("    Last log line: %s", head(lines[len(lines)-1], 150))
		p("  About %d h %02d min of this round left, until about %s (a rough guess). The next round follows.", left/60, left%60,
			now.Add(time.Duration(left)*time.Minute).Format("15:04 UTC"))
	}
	p("\nPARTS (tests/queue.txt; in this order)\n%s", strings.Join(rows, "\n"))
	if failed == nil {
		failed = []string{"  Nothing."}
	}
	p("\nFAILED\n%s", strings.Join(failed, "\n"))
	if again != nil {
		p("\nFAILED, THEN PASSED (a bug that shows now and then, unless the test or a driver was corrected in between)\n%s", strings.Join(again, "\n"))
	}
	if notes, err := os.ReadFile(q.path("notes.txt")); err == nil {
		p("\nNOTES (build/logs/notes.txt)\n  %s", strings.ReplaceAll(strings.TrimSpace(string(notes)), "\n", "\n  "))
	}
	p("\nVERSIONS UNDER TEST (a part runs again when a driver of it changed)")
	for _, d := range []string{".", "luks", "ext4", "btrfs"} {
		out, _ := exec.Command("git", "-C", filepath.Join(q.root, d), "log", "-1", "--format=%h %s").Output()
		p("  %-6s %s", strings.Replace(d, ".", "root", 1), strings.TrimSpace(string(out)))
	}

	tmp := filepath.Join(q.root, ".STATE.tmp")
	if err := os.WriteFile(tmp, []byte(o.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(q.root, "STATE.txt"))
}
