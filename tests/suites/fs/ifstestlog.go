// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"regexp"
	"strings"

	"volume-drivers.test/internal/common/report"
)

// An entry of ntlog's: "+TEST+KIND : text", then lines "Name : value" until the next one or "WDKTUID".
var (
	ifsEntryRE  = regexp.MustCompile(`\+TEST\+(\w+)\s*:`)
	ifsStatusRE = regexp.MustCompile(`Status-Test: (\w+):(\w+)`)
	ifsFieldRE  = regexp.MustCompile(`^(\w[\w ]*?)\s*:(.*)$`)
)

// ifsStates are the states that ntlog's kinds of entries mean, and ifsRanks how bad each is.
var (
	ifsStates = map[string]string{
		"SEV1":  "FAIL",
		"SEV2":  "FAIL",
		"SEV3":  "FAIL",
		"ABORT": "FAIL",
		"BLOCK": "BLOCK",
		"WARN":  "WARN",
	}

	ifsRanks = map[string]int{"PASS": 0, "WARN": 1, "BLOCK": 2, "FAIL": 3}
)

// ifsWholeGroup stands for a test's name in the outcome of a group that couldn't begin.
const ifsWholeGroup = "*"

// ifsLog reads IfsTest's log.
type ifsLog struct {
	outcomes Outcomes
	current  string   // the test that the last status named, as "Group:Test"
	state    string   // that the entry being read means; "": none is
	entry    []string // its lines
}

// parseIfsTest returns the worst state that each test had.
func parseIfsTest(text string) Outcomes {
	log := &ifsLog{outcomes: Outcomes{}}

	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		log.readLine(line)
	}

	log.endEntry()

	return log.outcomes
}

func (l *ifsLog) readLine(line string) {
	found := ifsEntryRE.FindStringSubmatchIndex(line)

	if found == nil {
		if strings.HasPrefix(line, "WDKTUID") {
			l.endEntry()
		} else if l.state != "" {
			l.entry = append(l.entry, line)
		}

		return
	}

	l.endEntry()

	if status := ifsStatusRE.FindStringSubmatch(line); status != nil {
		l.current = status[1] + ":" + status[2]

		l.note(l.current, "PASS", "")

		return
	}

	l.state = ifsStates[line[found[2]:found[3]]]
	l.entry = []string{strings.TrimSpace(line[found[1]:])}
}

// endEntry notes the entry that was being read, if one was.
func (l *ifsLog) endEntry() {
	if l.state == "" {
		return
	}

	fields := map[string]string{}

	for _, line := range l.entry {
		if found := ifsFieldRE.FindStringSubmatch(line); found != nil {
			fields[strings.TrimSpace(found[1])] = strings.TrimSpace(found[2])
		}
	}

	test := l.current
	group, name := fields["Group"], fields["Test"]

	if group != "" && name != "" {
		// (A group that couldn't begin is blocked under its own name: none of its tests ran, and the last
		// one that did has nothing to do with it.)
		if group != name {
			test = group + ":" + name
		} else if l.state == "BLOCK" {
			test = group + ":" + ifsWholeGroup
		}
	}

	if test != "" {
		words := strings.Fields(strings.Join(l.entry, " "))

		l.note(test, l.state, report.Head(strings.Join(words, " "), 400))
	}

	l.state = ""
}

func (l *ifsLog) note(test, state, detail string) {
	old, known := l.outcomes[test]

	if known && ifsRanks[state] <= ifsRanks[old.State] {
		return
	}

	l.outcomes[test] = Outcome{
		OK:     state == "PASS" || state == "WARN",
		State:  state,
		Detail: detail,
	}
}

// findLastStarted returns the last test that a log names, or nothing.
func findLastStarted(text string) string {
	found := ifsStatusRE.FindAllStringSubmatch(text, -1)

	if found == nil {
		return ""
	}

	last := found[len(found)-1]

	return last[1] + ":" + last[2]
}
