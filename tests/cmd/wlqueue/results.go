// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
)

// If a test was run with Driver Verifier its name has a label, e.g. "F1[ext4@luks]+verifier". LUKS'
// own tests don't have a filesystem, e.g. "L1".
var (
	resultRE = regexp.MustCompile(`(?m)^(\d\d:\d\d:\d\d) ===== (\w+(?:\[\S+?\])?)(\+\S+)?: (PASS|FAIL|ERROR) \((\d+) s`)
	startRE  = regexp.MustCompile(`(?m)^(\d\d:\d\d:\d\d) ===== (\w+(?:\[\S+?\])?(?:\+\S+)?): (.*)$`)
)

// result is the last result of a test in a log.
type result struct {
	test     string
	status   string
	at       string
	seconds  int
	failedAt string // time of the last failure, if there was one
}

func (q queue) readResults(name string) []result {
	log, _ := os.ReadFile(q.path(name + ".log"))

	return parseResults(string(log))
}

func parseResults(log string) []result {
	var results []result

	for _, found := range resultRE.FindAllStringSubmatch(log, -1) {
		seconds, _ := strconv.Atoi(found[5])
		r := result{
			test:    found[2],
			status:  found[4],
			at:      found[1],
			seconds: seconds,
		}

		if r.status != "PASS" {
			r.failedAt = r.at
		}

		i := slices.IndexFunc(results, func(old result) bool { return old.test == r.test })

		if i < 0 {
			results = append(results, r)

			continue
		}

		if r.failedAt == "" {
			r.failedAt = results[i].failedAt
		}

		results[i] = r
	}

	return results
}

func listPassed(results []result) []string {
	var tests []string

	for _, r := range results {
		if r.status == "PASS" {
			tests = append(tests, r.test)
		}
	}

	return tests
}

// countHours returns the total time of the tests in all logs. Some logs exist as copies, so each
// test is only counted once.
func (q queue) countHours() float64 {
	seen := map[string]bool{}
	_ = filepath.WalkDir(q.logs, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || filepath.Ext(path) != ".log" {
			return nil
		}

		log, _ := os.ReadFile(path)

		for _, line := range resultRE.FindAllString(string(log), -1) {
			seen[line] = true
		}

		return nil
	})

	sum := 0

	for line := range seen {
		sum += sumSeconds(line)
	}

	return float64(sum) / 3600
}

// sumSeconds returns the total time of all tests in a log, including repeated ones.
func sumSeconds(log string) int {
	sum := 0

	for _, found := range resultRE.FindAllStringSubmatch(log, -1) {
		seconds, _ := strconv.Atoi(found[5])
		sum += seconds
	}

	return sum
}
