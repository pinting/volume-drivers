// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F37",
		Name: "habits",
		Run:  habits,
		Title: "what programs take for granted, checked against NTFS: a copy of a file that is being written, zeroed ranges, when a " +
			"file's times change, what may be replaced or deleted, who may read a new file, wild pointers",
	})
}

// habitWords are what habits.exe is told of the file system: it leaves out the checks for what isn't there.
func habitWords(c *harness.Ctx) string {
	words := []string{}
	for _, w := range []struct {
		word string
		has  bool
	}{
		{"acl", c.FS.Caps().ACLs},
		{"streams", c.FS.Caps().Streams},
		{"sparse", c.FS.Caps().Sparse},
		{"posix", c.FS.Name() != "exfat"},
		{"hidden", c.FS.Name() != "ext4"},                              // WinExt4 has nowhere to keep the attribute
		{"clock", c.FS.Name() != "exfat"},                              // exFAT's change when the handle is closed, and count in 2 s
		{"linknames", c.FS.Name() != "exfat" && c.FS.Name() != "ext4"}, // ext4 doesn't store them with the file
	} {
		if w.has {
			words = append(words, w.word)
		}
	}
	if some := os.Getenv("HABITS"); some != "" { // such as @3-5: only these checks
		words = append(words, "'"+strings.ReplaceAll(some, ",", "' '")+"'")
	}
	return strings.Join(words, " ")
}

func habits(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f37", Size: 2 * GiB, NVMe: fsxOnNVMe(c)})
	out := c.PS(fmt.Sprintf("mkdir '%[1]s' | Out-Null; %[2]s '%[1]s' %[3]s 2>&1 | Out-String",
		v.Path("habits"), c.Tool("habits.exe"), habitWords(c)), 5*time.Minute).Stdout
	for _, line := range strings.Split(out, "\n") {
		c.Expect(!strings.HasPrefix(line, "BAD "), "F37: %s", strings.TrimSpace(strings.TrimPrefix(line, "BAD ")))
	}
	c.Expect(strings.Contains(out, "HABITS_DONE"), "F37 didn't get to its end: %s", report.Tail(out, 2000))
	c.Logf("F37: %d checks", strings.Count(out, "OK "))
	settled(c, v)
}
