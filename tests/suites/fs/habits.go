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

// listHabitWords are what habits.exe is told of the file system: it leaves out the checks for what isn't there.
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
		{word: "clock", has: name != "exfat"}, // exFAT's change when the handle is closed, and count in 2 s
		{word: "linknames", has: name != "exfat"},
		{word: "cancel", has: name != "exfat"}, // CancelSynchronousIo waits for the oplock's holder there, on a plain disk as well
		{word: "objectid", has: name == "ntfs" || name == "ext4"},
		{word: "dataname", has: caps.Streams && name != "ext4"}, // its streams are small, and somewhere else than the data
	} {
		if feature.has {
			words = append(words, feature.word)
		}
	}

	if only := os.Getenv("HABITS"); only != "" { // such as "stream,by ID": only the checks with that in their names
		words = append(words, "'@"+strings.ReplaceAll(only, ",", "' '@")+"'")
	}

	return strings.Join(words, " ")
}

func testHabits(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f37", Size: 2 * GiB, NVMe: canUseNVMe(c)})

	checkHabits(c, v.Path("habits_folder"), "mkdir '%s' | Out-Null")

	if c.FS.Name() == "btrfs" { // where a file's number says nothing without the subvolume's
		checkHabits(c, v.Path("habits_subvolume"), `C:\opt\bin\btrfs.exe subvolume create '%s' | Out-Null`)
	}

	checkSettled(c, v)
}

// checkHabits runs the checks in a folder that is made with a command.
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

// listKnownDifferences gives the lines of known/habits_<fs>.txt: "check: difference". One that ends in * stands for all
// that begin like it.
func listKnownDifferences(fs string) []string {
	text, err := knownFailures.ReadFile("known/habits_" + fs + ".txt")

	if err != nil {
		return nil // as NTFS in everything
	}

	return strings.Split(strings.TrimSpace(string(text)), "\n")
}

// findUnknown takes what a check has found ("check: difference; difference;") apart, and leaves out what is known.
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
