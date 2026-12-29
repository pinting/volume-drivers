// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F29",
		Name: "everyday-programs",
		Run:  testEveryday,
		// the last step deletes thousands of files
		KeepsNTFS: true,
		Title: "what Windows and its programs do all day: robocopy (a second run copies nothing), tar, ZIP files, saving with ReplaceFile, " +
			"programs run from the volume, a virtual disk on it, change notifications, the recycle bin, a build's worth of small files",
	})
}

//go:embed everyday.ps1
var everydayScript string

func testEveryday(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f29", Size: 1536 * MiB, NVMe: canUseNVMe(c)})

	c.PushTree()

	command := fmt.Sprintf("$V = '%s:'; $Tools = '%s'\n%s", v.Letter, strings.TrimSuffix(c.Tool(""), `\`), everydayScript)
	out := c.RunPS(command, 30*time.Minute).Stdout

	c.Logf("F29:\n%s", strings.TrimSpace(out))
	c.Expect(strings.Contains(out, "EVERYDAY_DONE") && !strings.Contains(out, "FAIL"),
		"F29: %s", report.Tail(out, 4000))

	checkSettled(c, v)

	if canUseNVMe(c) {
		CheckNVMeStarts(c)
	}
}

// CheckNVMeStarts checks that another NVMe disk can be used after removing the one with the volume.
// Windows' virtual disk driver keeps a reference to the device that a volume names as its disk.
// When WinLUKS returned the NVMe disk itself, the NVMe driver couldn't be unloaded, and no NVMe
// disk worked until the next restart.
func CheckNVMeStarts(c *harness.Ctx) {
	img := c.Path("next.img")

	c.Must(image.CreateSparse(img, 64*MiB), "creating %s", img)
	c.Attach("f29next", img, harness.DiskOpts{NVMe: true})
	c.Detach("f29next")
}
