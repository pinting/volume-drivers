// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:         "F22",
		Name:       "safe-removal",
		Run:        safeRemoval,
		OnlyEnc:    "none",
		OnlyEncWhy: "plain USB disks (F6 covers WinLUKS's)",
		Title: "\"Safely remove\" of a plain USB disk with the FS mounted: vetoed while a file is open, " +
			"allowed when idle; what was written just before is on the disk; replug reads it back",
	})
}

func safeRemoval(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 22, 777777)}
	v := c.NewVolume(harness.VolumeSpec{ID: "f22", Size: 128 * MiB, Removable: true})
	putFiles(c, v, files)

	// vetoed while a file is open; the volume stays as it was
	holder, err := c.G.HoldOpen(v.Path("held.txt"), 10*time.Minute)
	c.Must(err, "holding a file open")
	out := ejector(c, "f22")
	c.Expect(strings.Contains(out, "EJECT_VETOED"), "safe removal not vetoed with a file open:\n%s", out)
	c.Expect(c.SHA(v.Path("a.bin")) == files.Tree()["a.bin"], "a.bin unreadable or wrong after the vetoed removal")
	c.G.Kill(holder)
	time.Sleep(3 * time.Second)

	// idle: allowed, and a file written just before (not flushed) is on the disk
	late := []byte(strings.Repeat("written just before the safe removal. ", 300))
	c.MustPS(fmt.Sprintf("[IO.File]::WriteAllText('%s', '%s')", v.Path("late.txt"), late), time.Minute)
	out = ejector(c, "f22")
	for try := 0; try < 2 && strings.Contains(out, "EJECT_VETOED"); try++ {
		// Explorer or the indexer may look at a new volume just then: a user tries again
		c.Logf("F22: safe removal vetoed when idle (try %d):\n%s", try+1, out)
		time.Sleep(5 * time.Second)
		out = ejector(c, "f22")
	}
	c.Expect(strings.Contains(out, "EJECT_OK"), "safe removal of the idle volume failed:\n%s", out)
	time.Sleep(3 * time.Second)
	v.Unplug()

	want := files.Tree()
	want["late.txt"] = image.Files{"late.txt": late}.Tree()["late.txt"]
	v.HostVerify(want, "held.txt", "System Volume Information", "$RECYCLE.BIN")

	// replugged, it mounts and reads back
	v.Plug()
	v.Mount()
	c.Expect(c.SHA(v.Path("a.bin")) == want["a.bin"], "a.bin wrong after the replug")
	c.Expect(c.SHA(v.Path("late.txt")) == want["late.txt"], "late.txt wrong after the replug")
	v.Unmount()
}
