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

// skipPulledNTFS returns why this isn't tested for NTFS. Windows' NTFS extends the bitmap of the
// MFT without clearing the new part. If the disk is unplugged at that point it contains whatever
// was on the disk before, and chkdsk complains ("BITMAP attribute is incorrect"), although all of
// the files are there. Plain NTFS does the same on a disk filled with random data, which is what a
// new container looks like.
func skipPulledNTFS(fileSystem string, encrypted bool) string {
	if fileSystem == "ntfs" && encrypted {
		return "a bug of NTFS's own"
	}

	return ""
}

// testPulledAfterCopy checks that anything a program has done is on the disk one second later,
// rather than at the time of the filesystem's next commit. This is because Windows says that
// there's no need to eject a USB disk.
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

		if c.FS.Name() == "ntfs" || c.FS.Name() == "exfat" { // Windows' own drivers have their own rules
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

// testPulledWhileOpen checks files that never get flushed or closed: a log, a document that's saved
// but still open, and a file that grew by several megabytes. On a disk with the quick removal
// policy these have to be there after a few seconds.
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

		if c.FS.Name() == "ntfs" || c.FS.Name() == "exfat" { // Windows' own drivers have their own rules
			c.Logf("F43, round %d: %s", round, out)

			continue
		}

		c.Expect(out == "DONE", "F43, round %d: after the disk was pulled out: %s", round, out)
	}

	// exFAT has no journal, and only records the clusters allocated for an open file when this is
	// flushed or closed. If the disk is unplugged before that, it allocates the same clusters again
	// for the next file. This also happens on a plain disk.
	if c.FS.Name() == "exfat" {
		return
	}

	checkSettled(c, v)
}
