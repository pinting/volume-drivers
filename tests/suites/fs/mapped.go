// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F31",
		Name:  "mapped-deleted",
		Run:   testMappedDeleted,
		Title: "a file that a program has mapped is deleted or replaced: the program still sees its data, and the space is free again once it's done",
	})

	harness.Register(harness.Test{
		ID:   "F32",
		Name: "pulled-while-read",
		Run:  testPulledWhileRead,
		// this also happens on a plain disk
		KeepsNTFS: true,
		Title:     "a USB disk pulled out again and again while programs open and read its files: Windows goes on, and the files are all there",
	})
}

var mappedStep = regexp.MustCompile(`(?m)^(.+): error (\d+), (\d+) of \d+ pages of the view wrong, (\d+) other files wrong`)

func testMappedDeleted(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f31", Size: 700 * MiB, NVMe: canUseNVMe(c)})
	before := readFreeSpace(c, v)
	command := fmt.Sprintf("%s mapped %s 2>&1 | Out-String", c.Tool("shared.exe"), v.Path(""))
	out := c.RunPS(command, 10*time.Minute).Stdout

	c.Logf("F31:\n%s", strings.TrimSpace(out))

	steps := mappedStep.FindAllStringSubmatch(out, -1)

	c.Expect(len(steps) == 3 && strings.Contains(out, "MAPPED_DONE"), "F31: %s", out)

	for _, s := range steps {
		what, code, view, others := s[1], s[2], s[3], s[4]

		switch {
		case c.FS.Name() == "exfat" && code != "0":
			continue // there are no POSIX semantics on this filesystem, so a mapped file can't be deleted
		case c.FS.Name() == "ntfs" && what == "replace":
			view = "0" // after a replacement NTFS shows zeroes
		}

		c.Expect(code == "0" && view == "0" && others == "0", "F31: %s", s[0])
	}

	// Windows keeps the pages of files that are no longer in use. Our filesystems release them without
	// waiting for Windows to need the memory, unlike NTFS.
	patience := 3 * time.Minute

	if c.FS.Name() == "ntfs" {
		patience = time.Second
	}

	freed := wait.Until(patience, 5*time.Second, func() bool { return readFreeSpace(c, v) > before-8*MiB })

	c.Expect(freed || c.FS.Name() == "ntfs",
		"F31: %d MiB of the deleted files' space aren't free after 3 minutes", (before-readFreeSpace(c, v))/MiB)

	checkSettled(c, v)
}

func readFreeSpace(c *harness.Ctx, v *harness.Volume) int64 {
	script := fmt.Sprintf("([IO.DriveInfo]'%s:').AvailableFreeSpace", v.Letter)
	n, err := strconv.ParseInt(strings.TrimSpace(c.MustRunPS(script, time.Minute)), 10, 64)

	c.Must(err, "reading the free space")

	return n
}

// testPulledWhileRead tests for a deadlock that WinBtrfs once had. On the first cached read of a
// volume the cache manager asks for the volume's name while holding the file's locks. The removal
// of the disk was waiting for these, while holding the lock needed for the name. This is very
// unlikely to happen, and this test never managed to reproduce it with that driver.
func testPulledWhileRead(c *harness.Ctx) {
	const files, rounds = 200, 12
	rng := rand.New(rand.NewPCG(c.Seed, 32))
	v := c.NewVolume(harness.VolumeSpec{ID: "f32", Size: 512 * MiB})

	script := fmt.Sprintf(`for ($i = 0; $i -lt %d; $i++) { [IO.File]::WriteAllText("%s:\f$i", "file $i".PadRight(5000)) }`, files, v.Letter)

	c.MustRunPS(script, 2*time.Minute)
	v.Remount()

	command := fmt.Sprintf(`%s readers %s %d 1 %d`, c.Tool("shared.exe"), v.Path(""), files, rounds*30)

	c.Spawn(command, c.Tool("readers.txt"))

	defer c.RunPS("Stop-Process -Name shared -Force -ErrorAction SilentlyContinue", time.Minute)

	for round := 0; round < rounds; round++ {
		time.Sleep(time.Duration(rng.IntN(1200)) * time.Millisecond)
		v.Unplug()
		c.MustRunPS("'still there'", time.Minute)
		v.Insert()
	}

	c.RunPS("Stop-Process -Name shared -Force", time.Minute)

	out := strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`$lost = 0
for ($i = 0; $i -lt %d; $i++) { try { if ([IO.File]::ReadAllText("%s:\f$i") -ne "file $i".PadRight(5000)) { $lost++ } } catch { $lost++ } }
"lost $lost"`, files, v.Letter), 2*time.Minute))

	c.Expect(out == "lost 0", "F32: after %d removals (of %d files): %s", rounds, files, out)
	checkSettled(c, v)
}
