// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B27",
		Name:    "btrfs-old-handles",
		OnlyEnc: "none",
		Run:     testOldHandles,
		Title: "requests that Windows' own programs don't make: changes in a read-only subvolume through old handles, handles from before the volume was dismounted, unknown inode flags, " +
			"files without checksums, the data of a file with two names, data that become a stream and back; what each disk of a RAID0 holds, after one was added",
	})
}

// faults collects the problems found by the guest tool.
type faults struct {
	c    *harness.Ctx
	list []string
}

func (f *faults) try(command, args string) {
	out, ok := tryTool(f.c, command, args)

	f.c.Logf("%s: %s", f.c.Test.ID, out)

	if !ok {
		f.list = append(f.list, out)
	}
}

func testOldHandles(c *harness.Ctx) {
	f := &faults{c: c}

	checkOddRequests(c, f)
	checkDiskUsage(c, f)
	c.Expect(len(f.list) == 0, "B27: %s", strings.Join(f.list, "\n"))
}

func checkOddRequests(c *harness.Ctx, f *faults) {
	c.FS = btrfsfs.New("--inode-flags", "nodatasum:plain.bin")
	v := c.NewVolume(harness.VolumeSpec{
		ID:   "b27",
		Size: 400 * mib,
		HostFiles: image.Files{
			"plain.bin": pattern.Bytes(c.Seed, 2700, 3*mib+123),
			"other.bin": pattern.Bytes(c.Seed, 2701, mib),
		},
	})

	f.try("oldhandles", v.Letter)
	f.try("streams", v.Letter)
	v.Remount()
	f.try("streamsagain", v.Letter)
	f.try("oldmount", v.Letter)
	runTool(c, "compress", v.Path("plain.bin")) // sets the flags, but the existing data still has no checksums
	runTool(c, "compress", v.Path("other.bin"))
	v.Eject()

	ok, out := v.HostCheckResult() // this checks the data as well

	if !ok {
		f.list = append(f.list, "the host's check: "+out)
	}
}

// checkDiskUsage creates chunks on two disks, and then one on three disks.
func checkDiskUsage(c *harness.Ctx, f *faults) {
	a := newArray(c, "b27r", "raid0", 2)

	restartArrayDisk(c, a)
	fillFile(c, a.letter, "before", 20)
	runTool(c, "adddev", fmt.Sprintf("%s %d", a.letter, a.plugInNew(3)))
	fillFile(c, a.letter, "after", 600)
	f.try("usage", a.letter)
	a.finish()
	c.Detach("b27ra3")
	c.Must(os.Remove(a.getAddedImage(3)), "removing an image")
}

const restartDiskScript = `
$id = @(Get-PnpDevice -PresentOnly | Where-Object InstanceId -like 'USBSTOR*WLB27RD1*').InstanceId
pnputil /restart-device "$id" | Out-Null
"restarted: $LASTEXITCODE"
$there = $false
$why = ''
for ($i = 0; $i -lt 30 -and -not $there; $i++) {
    Start-Sleep 1
    try { $there = Test-Path {{l}}:\ } catch { $why = "$_" }
}
if ($there) { 'BACK' } else { "not there: $why" }`

// restartArrayDisk removes a disk and brings it back immediately. Windows also does this by itself
// when it first sees a disk after booting.
func restartArrayDisk(c *harness.Ctx, a *array) {
	out := joinLines(c.RunPS(renderPS(restartDiskScript, a.letter), 5*time.Minute).Stdout)

	c.Logf("B27: a disk of the array restarted: %s", out)
	c.Expect(strings.Contains(out, "BACK"), "B27: the array after one of its disks was restarted: %s", out)
}

// fillFile writes a file of this size in MiB, always with the same data.
func fillFile(c *harness.Ctx, letter, name string, size int) {
	c.MustRunPS(renderPS(`$b = New-Object byte[] 1MB
(New-Object Random 1).NextBytes($b)
$f = [IO.File]::Create('{{l}}:\{{name}}')
for ($i = 0; $i -lt {{size}}; $i++) { $f.Write($b, 0, $b.Length) }
$f.Close()`, letter, "name", name, "size", size), 5*time.Minute)
}
