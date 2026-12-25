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
		ID:   "F30",
		Name: "pulled-after-copy",
		Run:  pulledAfterCopy,
		SkipOn: func(fileSystem string, encrypted bool) string {
			// Windows' NTFS makes the MFT's bitmap longer without clearing the new part: pulled out then, it has
			// whatever the disk held there, and chkdsk complains ("BITMAP attribute is incorrect"; the files are all
			// there). Plain NTFS does so on a disk filled with random data; a new container reads like one.
			if fileSystem == "ntfs" && encrypted {
				return "a bug of NTFS's own"
			}

			return ""
		},
		Title: "a USB disk pulled out a second after files were copied, renamed and deleted on it, without \"Safely remove\" (Windows' quick-removal policy): all of it is there",
	})

	harness.Register(harness.Test{
		ID:    "F43",
		Name:  "pulled-while-open",
		Run:   pulledWhileOpen,
		Title: "a USB disk pulled out while a program has files open that it wrote to a few seconds before: what it wrote is there",
	})
}

// pulledAfterCopy: Windows tells people that a USB disk needn't be ejected, so what a program did is on
// the disk a second later, not when the file system's next commit is due.
func pulledAfterCopy(c *harness.Ctx) {
	const files = 300
	v := c.NewVolume(harness.VolumeSpec{ID: "f30", Size: 512 * MiB})

	c.MustRunPS(fmt.Sprintf(`$v = '%s:'
mkdir "$v\old" | Out-Null
[IO.File]::WriteAllText("$v\gone.txt", 'gone'); [IO.File]::WriteAllText("$v\before.txt", 'renamed')`, v.Letter), time.Minute)

	for round := 0; round < 3; round++ {
		c.MustRunPS(fmt.Sprintf(`$v = '%s:'; $r = %d
mkdir "$v\copy$r" | Out-Null
for ($i = 0; $i -lt %d; $i++) { [IO.File]::WriteAllText("$v\copy$r\f$i.txt", "round $r, file $i") }
if ($r -eq 0) { [IO.File]::Delete("$v\gone.txt") }
if ($r -eq 1) { [IO.File]::Move("$v\before.txt", "$v\after.txt") }
if ($r -eq 2) { [IO.Directory]::Move("$v\old", "$v\new") }
Start-Sleep 1`, v.Letter, round, files), 2*time.Minute)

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

		c.Expect(strings.TrimSpace(out) == "lost 0", "F30, round %d: after the disk was pulled out (of %d files): %s", round, files, strings.TrimSpace(out))
	}

	settled(c, v)
}

// pulledWhileOpen: a log, a document that is saved but not closed, a file that grew by megabytes. Nobody flushes or closes
// them, but a disk with the quick-removal policy has them a few seconds later.
func pulledWhileOpen(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "f43", Size: 512 * MiB})

	c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllBytes('%s', (New-Object byte[] 100000))`, v.Path("old.bin")), time.Minute)
	time.Sleep(3 * time.Second)

	for round := range 3 {
		// (the handles go with the process, but only after the disk has)
		c.MustRunPS(fmt.Sprintf(`$script = @'
$r = %[2]d
$share = [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete
$log = New-Object IO.FileStream("%[1]s:\log$r.txt", 'Create', 'Write', $share, 1)
for ($i = 0; $i -lt 100; $i++) { $b = [Text.Encoding]::ASCII.GetBytes(('round {0}, line {1:d4}' -f $r, $i) + "`+"`n"+`"); $log.Write($b, 0, $b.Length) }
$old = New-Object IO.FileStream("%[1]s:\old.bin", 'Open', 'ReadWrite', $share, 1)
$b = [byte[]](,(65 + $r) * 5000); [void]$old.Seek(50000 + 10000 * $r, 'Begin'); $old.Write($b, 0, $b.Length)
$big = New-Object IO.FileStream("%[1]s:\big$r.bin", 'Create', 'Write', $share, 1)
$b = [byte[]](,(97 + $r) * 700000); for ($i = 0; $i -lt 5; $i++) { $big.Write($b, 0, $b.Length) }
Set-Content C:\f43.written 'yes'
Start-Sleep 60
'@
Remove-Item C:\f43.written -ErrorAction SilentlyContinue
$p = Start-Process powershell -PassThru -WindowStyle Hidden -ArgumentList '-NoProfile', '-EncodedCommand', ([Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($script)))
for ($i = 0; $i -lt 300 -and -not (Test-Path C:\f43.written); $i++) { Start-Sleep -Milliseconds 100 }
if (-not (Test-Path C:\f43.written)) { throw 'nothing was written' }
Start-Sleep 3
Set-Content C:\f43.pid $p.Id`, v.Letter, round), 2*time.Minute)

		v.Unplug()
		c.RunPS(`Stop-Process -Force (Get-Content C:\f43.pid) -ErrorAction SilentlyContinue; Remove-Item C:\f43.*`, time.Minute)
		v.Insert()

		out := strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`$r = %[2]d
$t = ''; for ($i = 0; $i -lt 100; $i++) { $t += ('round {0}, line {1:d4}' -f $r, $i) + "`+"`n"+`" }
function Is($what, $ok) { if (-not $ok) { "$what isn't what was written" } }
Is 'the log' ((Test-Path '%[1]s:\log%[2]d.txt') -and [IO.File]::ReadAllText('%[1]s:\log%[2]d.txt') -ceq $t)
$b = [IO.File]::ReadAllBytes('%[1]s:\old.bin')
Is 'the old file' ($b.Length -eq 100000 -and [Text.Encoding]::ASCII.GetString($b, 50000 + 10000 * $r, 5000) -ceq [string]::new([char](65 + $r), 5000))
$b = if (Test-Path '%[1]s:\big%[2]d.bin') { [IO.File]::ReadAllBytes('%[1]s:\big%[2]d.bin') } else { @() }
Is "the big file ($($b.Length) bytes)" ($b.Length -eq 3500000 -and [Text.Encoding]::ASCII.GetString($b) -ceq [string]::new([char](97 + $r), 3500000))
'DONE'`, v.Letter, round), 2*time.Minute))

		if c.FS.Name() == "ntfs" || c.FS.Name() == "exfat" { // Windows' own drivers do as they please
			c.Logf("F43, round %d: %s", round, out)

			continue
		}

		c.Expect(out == "DONE", "F43, round %d: after the disk was pulled out: %s", round, out)
	}

	settled(c, v)
}
