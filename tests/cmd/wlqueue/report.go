// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func head(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}

	return s
}

// writeState writes STATE.txt.
func (q queue) writeState() error {
	text, err := q.state(time.Now().UTC())

	if err != nil {
		return err
	}

	tmp := filepath.Join(q.root, ".STATE.tmp")

	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}

	return os.Rename(tmp, filepath.Join(q.root, "STATE.txt"))
}

// state is the text of STATE.txt.
func (q queue) state(now time.Time) (string, error) {
	parts, err := q.plan()

	if err != nil {
		return "", err
	}

	current := ""

	if q.pid() != 0 {
		b, _ := os.ReadFile(q.path("current"))
		current = string(b)
	}

	round := q.progress(parts, current)

	var o strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&o, format+"\n", args...) }

	p("STATE.txt: how the tests are progressing. Written by build/wlqueue every 30 seconds; don't edit.")
	p("Updated: %s. If that is more than 2 minutes ago, it has stopped: build/wlqueue start.", now.Format("2006-01-02 15:04:05 UTC"))

	// what whoever continues must know first: the goal, the rules, what's next
	if text, err := os.ReadFile(q.path("handover.txt")); err == nil {
		p("\n%s", strings.TrimSpace(string(text)))
	}

	p("\nNOW\n%s", q.now(now, current, round.left))
	p("\nPARTS (tests/queue.txt; in this order)\n%s", strings.Join(round.rows, "\n"))

	if round.failed == nil {
		round.failed = []string{"  Nothing."}
	}

	p("\nFAILED\n%s", strings.Join(round.failed, "\n"))

	if round.again != nil {
		p("\nFAILED, THEN PASSED (a bug that shows now and then, unless the test or a driver was corrected in between)\n%s", strings.Join(round.again, "\n"))
	}

	if notes, err := os.ReadFile(q.path("notes.txt")); err == nil {
		p("\nNOTES (build/logs/notes.txt)\n  %s", strings.ReplaceAll(strings.TrimSpace(string(notes)), "\n", "\n  "))
	}

	p("\nVERSIONS UNDER TEST (a part runs again when a driver of it changed)")

	for _, d := range []string{".", "luks", "ext4", "btrfs"} {
		out, _ := exec.Command("git", "-C", filepath.Join(q.root, d), "log", "-1", "--format=%h %s").Output()

		p("  %-6s %s", strings.Replace(d, ".", "root", 1), strings.TrimSpace(string(out)))
	}

	return o.String(), nil
}

// progress is what the logs of a round tell, as lines of STATE.txt.
type progress struct {
	rows   []string // one for each part
	failed []string
	again  []string // failed first, passed later
	left   int      // minutes, roughly
}

// progress reads the logs of all parts. current is the running one ("": none).
func (q queue) progress(parts []part, current string) (all progress) {
	for _, pt := range parts {
		results := q.results(pt.name)
		pass, fail, seconds := 0, 0, 0

		for _, r := range results {
			seconds += r.seconds

			switch {
			case r.status != "PASS":
				fail++
				all.failed = append(all.failed, fmt.Sprintf("  %s: %s: %s at %s   (grep -A30 '%s.*: %s' build/logs/%s.log)",
					pt.name, r.test, r.status, r.at, strings.NewReplacer("[", `\[`, "]", `\]`).Replace(r.test), r.status, pt.name))
			case r.failedAt != "":
				all.again = append(all.again, fmt.Sprintf("  %s: %s: failed at %s, passed at %s", pt.name, r.test, r.failedAt, r.at))

				fallthrough
			default:
				pass++
			}
		}

		status := "waiting"

		switch {
		case q.passed(pt):
			status = "PASSED"
		case pt.name == current:
			status = "RUNNING"
		case fail > 0:
			status = "FAILED"
		case len(results) > 0:
			status = "STOPPED HALFWAY"
		}

		if status != "PASSED" && status != "FAILED" {
			all.left += max(pt.minutes-seconds/60, 5)
		}

		all.rows = append(all.rows, fmt.Sprintf("  %-16s %-20s %3d passed %2d failed  ~%2d min  %s", status, pt.name, pass, fail, pt.minutes, pt.what))
	}

	return all
}

// now says what is running, and how long the round will take.
func (q queue) now(now time.Time, current string, left int) string {
	if q.pid() == 0 {
		return "  No test is running."
	}

	if current == "" {
		return "  Between two parts."
	}

	b, _ := os.ReadFile(q.path(current + ".log"))
	log := strings.TrimSpace(string(b))
	var out string

	if m := startRE.FindAllStringSubmatch(log, -1); m != nil {
		last := m[len(m)-1]
		out = fmt.Sprintf("  Part %s, test %s, since %s UTC:\n    %s\n", current, last[2], last[1], head(last[3], 150))
	}

	return out + fmt.Sprintf("    Last log line: %s\n  About %d h %02d min of this round left, until about %s (a rough guess). The next round follows.",
		head(log[strings.LastIndexByte(log, '\n')+1:], 150), left/60, left%60, now.Add(time.Duration(left)*time.Minute).Format("15:04 UTC"))
}
