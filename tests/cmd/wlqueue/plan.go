// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// part is a line in tests/queue.txt.
type part struct {
	name    string
	minutes int
	what    string
	args    []string // arguments for wltest run
}

func (q queue) readPlan() ([]part, error) {
	text, err := os.ReadFile(filepath.Join(q.root, "tests", "queue.txt"))

	if err != nil {
		return nil, err
	}

	return parsePlan(string(text))
}

func parsePlan(text string) ([]part, error) {
	var parts []part

	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		p, err := parsePart(line)

		if err != nil {
			return nil, fmt.Errorf("queue.txt:%d: %w", i+1, err)
		}

		if slices.ContainsFunc(parts, func(other part) bool { return other.name == p.name }) {
			return nil, fmt.Errorf("queue.txt:%d: a second %s", i+1, p.name)
		}

		parts = append(parts, p)
	}

	return parts, nil
}

func parsePart(line string) (part, error) {
	fields := strings.Split(line, "|")

	if len(fields) != 4 {
		return part{}, fmt.Errorf("not name | minutes | what | arguments")
	}

	minutes, err := strconv.Atoi(strings.TrimSpace(fields[1]))

	return part{
		name:    strings.TrimSpace(fields[0]),
		minutes: minutes,
		what:    strings.TrimSpace(fields[2]),
		args:    strings.Fields(fields[3]),
	}, err
}

func (p part) getFlag(name string) []string {
	i := slices.Index(p.args, name)

	if i < 0 || i+1 == len(p.args) {
		return nil
	}

	return strings.Split(p.args[i+1], ",")
}

// listDrivers returns the submodules that a part tests.
func (p part) listDrivers() []string {
	var drivers []string

	encs, systems := p.getFlag("--enc"), p.getFlag("--fs")

	for _, driver := range []string{"btrfs", "ext4"} {
		if slices.Contains(systems, driver) || slices.Contains(systems, "all") {
			drivers = append(drivers, driver)
		}
	}

	if slices.Contains(encs, "luks") || slices.Contains(encs, "all") {
		drivers = append(drivers, "luks")
	}

	return drivers
}

// withSkip returns the arguments with additional tests to skip.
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
