// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:     "F30",
		Name:   "pulled-after-copy",
		Run:    testPulledAfterCopy,
		SkipOn: skipPulledNTFS,
		Title:  "a USB disk pulled out a second after files were copied, renamed and deleted on it, without \"Safely remove\" (Windows' quick-removal policy): all of it is there",
	})

	harness.Register(harness.Test{
		ID:     "F43",
		Name:   "pulled-while-open",
		Run:    testPulledWhileOpen,
		SkipOn: skipPulledNTFS,
		Title:  "a USB disk pulled out while a program has files open that it wrote to a few seconds before: what it wrote is there",
	})
}

// skipPulledNTFS: Windows' NTFS makes the MFT's bitmap longer without clearing the new part: pulled out then, it has
// whatever the disk held there, and chkdsk complains ("BITMAP attribute is incorrect"; the files are all there). Plain
// NTFS does so on a disk filled with random data; a new container reads like one.
func skipPulledNTFS(fileSystem string, encrypted bool) string {
	if fileSystem == "ntfs" && encrypted {
		return "a bug of NTFS's own"
	}

	return ""
}

// testPulledAfterCopy: Windows tells people that a USB disk needn't be ejected, so what a program did is on
// the disk a second later, not when the file system's next commit is due.
func testPulledAfterCopy(c *harness.Ctx) {
	const files = 300
	v := c.NewVolume(harness.VolumeSpec{ID: "f30", Size: 512 * MiB})

	c.MustRunPS(fmt.Sprintf(`$v = '%s:'
mkdir "$v\old" | Out-Null
[IO.File]::WriteAllText("$v\gone.txt", 'gone'); [IO.File]::WriteAllText("$v\before.txt", 'renamed')`, v.Letter), time.Minute)

	for round := 0; round < 3; round++ {
		pause := 1

		if c.IsHostBusy() {
			pause = 60
		}

		c.MustRunPS(fmt.Sprintf(`$v = '%s:'; $r = %d
mkdir "$v\copy$r" | Out-Null
for ($i = 0; $i -lt %d; $i++) { [IO.File]::WriteAllText("$v\copy$r\f$i.txt", "round $r, file $i") }
if ($r -eq 0) { [IO.File]::Delete("$v\gone.txt") }
if ($r -eq 1) { [IO.File]::Move("$v\before.txt", "$v\after.txt") }
if ($r -eq 2) { [IO.Directory]::Move("$v\old", "$v\new") }
Start-Sleep %d`, v.Letter, round, files, pause), 2*time.Minute)

		v.Unplug()
		v.Insert()

		out := c.MustRunPS(fmt.Sprintf(`$v = '%s:'; $r = %d; $lost = 0
for ($i = 0; $i -lt %d; $i++) {
    try { if ([IO.File]::ReadAllText("$v\copy$r\f$i.txt") -ne "round $r, file $i") { $lost++ } } catch { $lost++ }
}
"lost $lost"
if (Test-Path "$v\gone.txt") { 'the deleted file is back' }
if ($r -ge 1 -and -not (Test-Path "$v\after.txt")) { 'the renamed file has its old name' }
if ($r -ge 2 -and -not (Test-Path "$v\new")) { 'the renamed directory has its old name' }`, v.Letter, round, files), 2*time.Minute)

		if c.FS.Name() == "ntfs" || c.FS.Name() == "exfat" { // Windows' own drivers do as they please
			c.Logf("F30, round %d: %s", round, strings.TrimSpace(out))

			continue
		}

		c.Expect(strings.TrimSpace(out) == "lost 0",
			"F30, round %d: after the disk was pulled out (of %d files): %s", round, files, strings.TrimSpace(out))
	}

	checkSettled(c, v)
}

var (
	//go:embed pulled_write.ps1
	pulledWriteScript string

	//go:embed pulled_check.ps1
	pulledCheckScript string
)

// testPulledWhileOpen: a log, a document that is saved but not closed, a file that grew by megabytes. Nobody flushes or
// closes them, but a disk with the quick-removal policy has them a few seconds later.
func testPulledWhileOpen(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f43", Size: 512 * MiB})
	script := fmt.Sprintf(`[IO.File]::WriteAllBytes('%s', (New-Object byte[] 100000))`, v.Path("old.bin"))

	c.MustRunPS(script, time.Minute)
	time.Sleep(3 * time.Second)

	for round := range 3 {
		values := map[string]string{"l": v.Letter, "round": strconv.Itoa(round)}

		c.MustRunPS(harness.RenderPS(pulledWriteScript, values), 2*time.Minute)
		v.Unplug()
		c.RunPS(`Stop-Process -Force (Get-Content C:\f43.pid) -ErrorAction SilentlyContinue; Remove-Item C:\f43.*`, time.Minute)
		v.Insert()

		out := strings.TrimSpace(c.MustRunPS(harness.RenderPS(pulledCheckScript, values), 2*time.Minute))

		if c.FS.Name() == "ntfs" || c.FS.Name() == "exfat" { // Windows' own drivers do as they please
			c.Logf("F43, round %d: %s", round, out)

			continue
		}

		c.Expect(out == "DONE", "F43, round %d: after the disk was pulled out: %s", round, out)
	}

	// exFAT has no journal, and notes what an open file takes only at a flush or its close: pulled out before, it gives the
	// same clusters to the next file, on a plain disk as well.
	if c.FS.Name() == "exfat" {
		return
	}

	checkSettled(c, v)
}
