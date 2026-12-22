// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F30",
		Name:  "pulled-after-copy",
		Run:   pulledAfterCopy,
		Title: "a USB disk pulled out a second after files were copied, renamed and deleted on it, without \"Safely remove\" (Windows' quick-removal policy): all of it is there",
	})
}

// pulledAfterCopy: Windows tells people that a USB disk needn't be ejected, so what a program did is on
// the disk a second later, not when the file system's next commit is due.
func pulledAfterCopy(c *harness.Ctx) {
	const files = 300
	if c.FS.Name() == "ntfs" && c.Enc.Encrypted() {
		// Windows' NTFS makes the MFT's bitmap longer without clearing the new part: pulled out then, it has
		// whatever the disk held there, and chkdsk complains ("BITMAP attribute is incorrect"; the files are all
		// there). Plain NTFS does so on a disk filled with random data; a new container reads like one.
		c.Logf("F30: skipped: a bug of NTFS's own")
		return
	}
	v := c.NewVolume(harness.VolumeSpec{ID: "f30", Size: 512 * MiB})
	c.MustPS(fmt.Sprintf(`$v = '%s:'
mkdir "$v\old" | Out-Null
[IO.File]::WriteAllText("$v\gone.txt", 'gone'); [IO.File]::WriteAllText("$v\before.txt", 'renamed')`, v.Letter), time.Minute)

	for round := 0; round < 3; round++ {
		c.MustPS(fmt.Sprintf(`$v = '%s:'; $r = %d
mkdir "$v\copy$r" | Out-Null
for ($i = 0; $i -lt %d; $i++) { [IO.File]::WriteAllText("$v\copy$r\f$i.txt", "round $r, file $i") }
if ($r -eq 0) { [IO.File]::Delete("$v\gone.txt") }
if ($r -eq 1) { [IO.File]::Move("$v\before.txt", "$v\after.txt") }
if ($r -eq 2) { [IO.Directory]::Move("$v\old", "$v\new") }
Start-Sleep 1`, v.Letter, round, files), 2*time.Minute)
		v.Unplug()
		v.Plug()
		v.Mount()
		out := c.MustPS(fmt.Sprintf(`$v = '%s:'; $r = %d; $lost = 0
for ($i = 0; $i -lt %d; $i++) {
    try { if ([IO.File]::ReadAllText("$v\copy$r\f$i.txt") -ne "round $r, file $i") { $lost++ } } catch { $lost++ }
}
"lost $lost"
if (Test-Path "$v\gone.txt") { 'the deleted file is back' }
if ($r -ge 1 -and -not (Test-Path "$v\after.txt")) { 'the renamed file has its old name' }
if ($r -ge 2 -and -not (Test-Path "$v\new")) { 'the renamed directory has its old name' }`, v.Letter, round, files), 2*time.Minute)
		c.Expect(strings.TrimSpace(out) == "lost 0", "F30, round %d: after the disk was pulled out (of %d files): %s", round, files, strings.TrimSpace(out))
	}
	settled(c, v)
}
