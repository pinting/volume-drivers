// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B42",
		Name: "btrfs-log-shared-extent",
		Run:  testLogSharedExtent,
		Title: "a power cut after a forced write into a preallocated file that was already on the disk: the volume can be written to " +
			"afterwards, and all parts of the file are intact",
	})
}

// splitExtentScript preallocates 1 MiB for a file and writes to a part of it, so that all of its parts
// are in one extent, and commits this. It then forces a write into the last part to the disk, so that
// the log only has this part. The driver once trimmed the extent to the other parts in this case.
const splitExtentScript = `
Add-Type -Namespace W -Name K -MemberDefinition @'
[DllImport("kernel32.dll", SetLastError = true)]
public static extern bool SetFileInformationByHandle(Microsoft.Win32.SafeHandles.SafeFileHandle h, int type, ref long value, uint size);
'@
$f = [IO.File]::Open('{{l}}:\split.bin', 'Create', 'ReadWrite')
$size = [long]1048576
if (![W.K]::SetFileInformationByHandle($f.SafeFileHandle, 5, [ref]$size, 8)) { throw 'preallocating' }
$f.SetLength(1048576)
$b = New-Object byte[] 65536
for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = 1 + $i % 251 }
$f.Position = 65536
$f.Write($b, 0, $b.Length)
$f.Flush($true)
Write-VolumeCache {{l}}
$f.Position = 983040
$f.Write($b, 0, $b.Length)
$f.Flush($true)
$f.Close()`

const checkSplitScript = `
$b = [IO.File]::ReadAllBytes('{{l}}:\split.bin')
$bad = 0
for ($i = 0; $i -lt 1048576; $i++) {
    $part = [Math]::Floor($i / 65536)
    $want = if ($part -eq 1 -or $part -eq 15) { 1 + ($i % 65536) % 251 } else { 0 }
    if ($b[$i] -ne $want) { $bad++ }
}
try {
    [IO.File]::WriteAllText('{{l}}:\new.txt', 'x')
    Write-VolumeCache {{l}}
    [IO.File]::WriteAllText('{{l}}:\later.txt', 'x')
    $changed = 'writable'
} catch { $changed = "$_" }
"$($b.Length) $bad $changed"`

func testLogSharedExtent(c *harness.Ctx) {
	// a commit just before the cut would write what's in the log, so try this again if there isn't one
	for i := range 4 {
		if cutWithSplitExtent(c, fmt.Sprintf("b42_%d", i)) {
			return
		}
	}

	c.Fatalf("B42: the forced write was never in a log")
}

// cutWithSplitExtent cuts the power after the script, and checks the file after the next mount. It
// returns false if there was no log.
func cutWithSplitExtent(c *harness.Ctx, id string) bool {
	v := c.NewVolume(harness.VolumeSpec{ID: id, Size: 512 * mib, Cached: true, FUA: true, NVMe: true})
	cut := c.Path(id + "_cut.img")

	c.MustRunPS(renderPS(splitExtentScript, v.Letter), 5*time.Minute)

	_, err := v.Cache.CopyAfterCut(cut, c.Seed, 0)

	c.Must(err, "copying the disk")
	v.Eject()

	v.Cache = nil // from now on use the image file directly
	c.Must(os.Rename(cut, v.Image), "bringing back the copy")

	if !hasLog(c, v) {
		v.Done()
		return false
	}

	v.Insert()

	result := strings.TrimSpace(c.RunPS(renderPS(checkSplitScript, v.Letter), 5*time.Minute).Stdout)

	c.Expect(result == "1048576 0 writable", "B42: size, wrong bytes and changes after the cut: %s", result)
	v.CheckOut()
	v.Done()

	return true
}
