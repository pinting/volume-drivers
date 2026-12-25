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

// progress is what the logs of a round tell, as lines of STATE.txt.
type progress struct {
	rows   []string // one for each part
	failed []string
	again  []string // failed first, passed later
	left   int      // minutes, roughly
}

// writeState writes STATE.txt.
func (q queue) writeState() error {
	text, err := q.describeState(time.Now().UTC())

	if err != nil {
		return err
	}

	written := filepath.Join(q.root, ".STATE.tmp")

	if err := os.WriteFile(written, []byte(text), 0o644); err != nil {
		return err
	}

	return os.Rename(written, filepath.Join(q.root, "STATE.txt"))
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
	sections := []string{
		"STATE.txt: how the tests are progressing. Written by build/wlqueue every 30 seconds; don't edit.\n" +
			"Updated: " + now.Format("2006-01-02 15:04:05 UTC") +
			". If that is more than 2 minutes ago, it has stopped: build/wlqueue start.",
	}

	add := func(title, text string) {
		if text != "" {
			sections = append(sections, strings.TrimPrefix(title+"\n"+text, "\n"))
		}
	}

	add("", q.readText("handover.txt")) // what whoever continues must know first: the goal, the rules, what's next
	add("NOW", q.describeNow(now, current, round.left))
	add("PARTS (tests/queue.txt; in this order)", strings.Join(round.rows, "\n"))

	if round.failed == nil {
		round.failed = []string{"  Nothing."}
	}

	add("FAILED", strings.Join(round.failed, "\n"))
	add("FAILED, THEN PASSED (a bug that shows now and then, unless the test or a driver was corrected in between)",
		strings.Join(round.again, "\n"))

	add("NOTES (build/logs/notes.txt)", indent(q.readText("notes.txt")))
	add("VERSIONS UNDER TEST (a part runs again when a driver of it changed)", q.describeVersions())

	return strings.Join(sections, "\n\n") + "\n", nil
}

// readText returns the contents of a file among the logs, or nothing.
func (q queue) readText(name string) string {
	text, _ := os.ReadFile(q.path(name))

	return strings.TrimSpace(string(text))
}

func indent(text string) string {
	if text == "" {
		return ""
	}

	return "  " + strings.ReplaceAll(text, "\n", "\n  ")
}

// readProgress reads the logs of all parts. current is the running one ("": none).
func (q queue) readProgress(parts []part, current string) progress {
	var round progress

	for _, p := range parts {
		results := q.readResults(p.name)
		passed, failed, seconds := 0, 0, 0

		for _, r := range results {
			seconds += r.seconds

			if r.status != "PASS" {
				failed++

				round.failed = append(round.failed, describeFailure(p, r))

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

func describeFailure(p part, r result) string {
	pattern := strings.NewReplacer("[", `\[`, "]", `\]`).Replace(r.test)

	return fmt.Sprintf("  %s: %s: %s at %s   (grep -A30 '%s.*: %s' build/logs/%s.log)",
		p.name, r.test, r.status, r.at, pattern, r.status, p.name)
}

// describeNow says what is running, and how long the round will take.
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
