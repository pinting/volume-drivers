// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F37",
		Name: "habits",
		Run:  testHabits,
		Title: "what programs take for granted, checked against NTFS: a copy of a file that is being written, zeroed ranges, when a " +
			"file's times change, what may be replaced or deleted, who may read a new file, wild pointers",
	})
}

// listHabitWords returns what to tell habits.exe about the filesystem, so that it leaves out the
// checks for unsupported features.
func listHabitWords(c *harness.Ctx) string {
	caps, name := c.FS.Caps(), c.FS.Name()
	words := []string{}

	for _, feature := range []struct {
		word string
		has  bool
	}{
		{word: "acl", has: caps.ACLs},
		{word: "streams", has: caps.Streams},
		{word: "sparse", has: caps.Sparse},
		{word: "posix", has: name != "exfat"},
		{word: "clock", has: name != "exfat"}, // exFAT updates timestamps when the handle is closed, with a resolution of 2 s
		{word: "linknames", has: name != "exfat"},
		{word: "cancel", has: name != "exfat"}, // on exFAT CancelSynchronousIo waits for the owner of the oplock, including on a plain disk
		{word: "objectid", has: name == "ntfs" || name == "ext4"},
		{word: "dataname", has: caps.Streams && name != "ext4"}, // ext4 stores streams separately from the data, and they have to be small
	} {
		if feature.has {
			words = append(words, feature.word)
		}
	}

	if only := os.Getenv("HABITS"); only != "" { // only run the checks with one of these in their names, e.g. "stream,by ID"
		words = append(words, "'@"+strings.ReplaceAll(only, ",", "' '@")+"'")
	}

	return strings.Join(words, " ")
}

func testHabits(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f37", Size: 2 * GiB, NVMe: canUseNVMe(c)})

	checkHabits(c, v.Path("habits_folder"), "mkdir '%s' | Out-Null")

	if c.FS.Name() == "btrfs" { // file IDs are only unique within a subvolume
		checkHabits(c, v.Path("habits_subvolume"), `C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe subvolume create '%s' | Out-Null`)
	}

	checkSettled(c, v)
}

// checkHabits runs the checks in a directory, which gets created using the command in create.
func checkHabits(c *harness.Ctx, folder, create string) {
	c.MustRunPS(fmt.Sprintf(create, folder), time.Minute)

	command := fmt.Sprintf("%s '%s' %s 2>&1 | Out-String", c.Tool("habits.exe"), folder, listHabitWords(c))
	out := c.RunPS(command, 5*time.Minute).Stdout

	var problems []string

	known := listKnownDifferences(c.FS.Name())

	for _, line := range strings.Split(out, "\n") {
		if found, bad := strings.CutPrefix(line, "BAD "); bad {
			problems = append(problems, findUnknown(strings.TrimSpace(found), known)...)
		}
	}

	c.Expect(len(problems) == 0, "F37 in %s:\n%s", folder, strings.Join(problems, "\n"))

	c.Expect(strings.Contains(out, "HABITS_DONE"),
		"F37 in %s didn't get to its end: %s", folder, report.Tail(out, 2000))

	c.Expect(strings.Contains(out, "OK ") || strings.Contains(out, "BAD "), "F37 in %s: no check ran", folder)
	c.Logf("F37: %d checks in %s", strings.Count(out, "OK "), folder)
}

// listKnownDifferences returns the lines of known/habits_<fs>.txt, which have the form "check:
// difference". If a line ends in * it's a prefix.
func listKnownDifferences(fs string) []string {
	text, err := knownFailures.ReadFile("known/habits_" + fs + ".txt")

	if err != nil {
		return nil // there are no differences from NTFS
	}

	return strings.Split(strings.TrimSpace(string(text)), "\n")
}

// findUnknown splits the output of a check ("check: difference; difference;"), and returns the
// differences that aren't known.
func findUnknown(found string, known []string) []string {
	var unknown []string

	check, differences, _ := strings.Cut(found, ": ")

	for _, difference := range strings.Split(strings.TrimSuffix(differences, ";"), "; ") {
		line := check + ": " + difference

		isKnown := slices.ContainsFunc(known, func(k string) bool {
			beginning, all := strings.CutSuffix(k, "*")

			return line == k || all && strings.HasPrefix(line, beginning)
		})

		if !isKnown {
			unknown = append(unknown, line)
		}
	}

	return unknown
}
