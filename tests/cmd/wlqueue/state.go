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

// progress is the state of a round according to its logs, as lines to be printed.
type progress struct {
	rows   []string // one for each part
	failed []string
	again  []string // tests that failed at first but have passed since
	left   int      // approximate time left in minutes
}

// printState prints the progress of the current round.
func (q queue) printState() error {
	text, err := q.describeState(time.Now().UTC())

	if err != nil {
		return err
	}

	fmt.Print(text)

	return nil
}

func (q queue) describeState(now time.Time) (string, error) {
	parts, err := q.readPlan()

	if err != nil {
		return "", err
	}

	current := ""

	if q.findProcess() != 0 {
		current = q.readText("current")
	}

	round := q.readProgress(parts, current)

	var sections []string

	add := func(title, text string) {
		if text != "" {
			sections = append(sections, title+"\n"+text)
		}
	}

	add("NOW", q.describeNow(now, current, round.left))
	add("PARTS (tests/queue.txt; in this order)", strings.Join(round.rows, "\n"))

	if round.failed == nil {
		round.failed = []string{"  Nothing."}
	}

	add("FAILED", strings.Join(round.failed, "\n"))
	add("FAILED, THEN PASSED (a bug that shows now and then, unless the test or a driver was corrected in between)",
		strings.Join(round.again, "\n"))

	add("VERSIONS UNDER TEST (a part runs again when a driver of it changed)", q.describeVersions())

	return strings.Join(sections, "\n\n") + "\n", nil
}

// readText returns the contents of a file in the logs directory, or "" if there isn't one.
func (q queue) readText(name string) string {
	text, _ := os.ReadFile(q.path(name))

	return strings.TrimSpace(string(text))
}

// readProgress reads the logs of all parts. current is the part that's running, or "".
func (q queue) readProgress(parts []part, current string) progress {
	var round progress

	for _, p := range parts {
		results := q.readResults(p.name)
		passed, failed, seconds := 0, 0, 0

		for _, r := range results {
			seconds += r.seconds

			if r.status != "PASS" {
				failed++

				round.failed = append(round.failed, q.describeFailure(p, r))

				continue
			}

			passed++

			if r.failedAt != "" {
				round.again = append(round.again,
					fmt.Sprintf("  %s: %s: failed at %s, passed at %s", p.name, r.test, r.failedAt, r.at))
			}
		}

		status := q.getStatus(p, current, len(results), failed)

		if status != "PASSED" && status != "FAILED" {
			round.left += max(p.minutes-seconds/60, 5)
		}

		round.rows = append(round.rows, fmt.Sprintf("  %-16s %-20s %3d passed %2d failed  ~%2d min  %s",
			status, p.name, passed, failed, p.minutes, p.what))
	}

	return round
}

func (q queue) getStatus(p part, current string, results, failed int) string {
	switch {
	case q.hasPassed(p):
		return "PASSED"
	case p.name == current:
		return "RUNNING"
	case failed > 0:
		return "FAILED"
	case results > 0:
		return "STOPPED HALFWAY"
	default:
		return "waiting"
	}
}

func (q queue) describeFailure(p part, r result) string {
	pattern := strings.NewReplacer("[", `\[`, "]", `\]`).Replace(r.test)

	return fmt.Sprintf("  %s: %s: %s at %s   (grep -A30 '%s.*: %s' %s)",
		p.name, r.test, r.status, r.at, pattern, r.status, q.path(p.name+".log"))
}

// describeNow returns what's running at the moment and how long the round is going to take.
func (q queue) describeNow(now time.Time, current string, left int) string {
	if q.findProcess() == 0 {
		return "  No test is running."
	}

	if current == "" {
		return "  Between two parts."
	}

	log := q.readText(current + ".log")
	started := ""

	if found := startRE.FindAllStringSubmatch(log, -1); found != nil {
		last := found[len(found)-1]
		started = fmt.Sprintf("  Part %s, test %s, since %s UTC:\n    %s\n", current, last[2], last[1], cut(last[3], 150))
	}

	lastLine := log[strings.LastIndexByte(log, '\n')+1:]
	end := now.Add(time.Duration(left) * time.Minute).Format("15:04 UTC")

	return started + fmt.Sprintf("    Last log line: %s\n"+
		"  About %d h %02d min of this round left, until about %s (a rough guess). The next round follows.",
		cut(lastLine, 150), left/60, left%60, end)
}

func (q queue) describeVersions() string {
	var rows []string

	for _, dir := range []string{".", "luks", "ext4", "btrfs"} {
		out, _ := exec.Command("git", "-C", filepath.Join(q.root, dir), "log", "-1", "--format=%h %s").Output()
		name := strings.Replace(dir, ".", "root", 1)
		rows = append(rows, fmt.Sprintf("  %-6s %s", name, strings.TrimSpace(string(out))))
	}

	return strings.Join(rows, "\n")
}

func cut(text string, n int) string {
	runes := []rune(text)

	if len(runes) <= n {
		return text
	}

	return string(runes[:n]) + "..."
}
