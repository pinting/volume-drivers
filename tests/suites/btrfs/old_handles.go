// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B27",
		Name:    "btrfs-old-handles",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     oldHandles,
		Title: "requests that Windows' own programs don't make: changes in a read-only subvolume through old handles, unknown inode flags, " +
			"files without checksums, the data of a file with two names, data that become a stream and back; what each disk of a RAID0 holds, after one was added",
	})
}

func oldHandles(c *harness.Ctx) {
	c.FS = btrfsfs.With("--inode-flags", "nodatasum:plain.bin")
	files := image.Files{"plain.bin": pattern.Bytes(c.Seed, 2700, 3*mib+123), "other.bin": pattern.Bytes(c.Seed, 2701, mib)}
	v := c.NewVolume(harness.VolumeSpec{ID: "b27", Size: 400 * mib, HostFiles: files})
	var wrong []string
	try := func(command, args string) {
		out := strings.TrimSpace(c.PS(fmt.Sprintf(`cmd /c "%s %s %s 2>&1"`, c.Tool("btrtest.exe"), command, args), 5*time.Minute).Stdout)
		c.Logf("B27: %s", out)
		if !strings.Contains(out, strings.ToUpper(command)+"_OK") {
			wrong = append(wrong, out)
		}
	}
	try("oldhandles", v.Letter)
	try("streams", v.Letter)
	v.Remount()
	try("streamsagain", v.Letter)
	btrtest(c, "compress", v.Path("plain.bin")) // sets the flags; the data still has no checksums
	btrtest(c, "compress", v.Path("other.bin"))
	v.Unmount()
	v.Unplug()
	if ok, out := v.HostCheckResult(); !ok { // (it goes through the data, too)
		wrong = append(wrong, "the host's check: "+out)
	}

	// chunks over two disks, then one over three
	a := newArray(c, "b27r", "raid0", 2)
	fill := func(name string, size int) {
		c.MustPS(fmt.Sprintf(`$b = New-Object byte[] 1MB; (New-Object Random 1).NextBytes($b); $f = [IO.File]::Create('%s:\%s')
for ($i = 0; $i -lt %d; $i++) { $f.Write($b, 0, $b.Length) }; $f.Close()`, a.letter, name, size), 5*time.Minute)
	}
	// Windows restarts a disk by itself, too, when it first sees it after a boot: it goes, and comes back at once
	out := c.PS(fmt.Sprintf(`$id = @(Get-PnpDevice -PresentOnly | Where-Object InstanceId -like 'USBSTOR*WLB27RD1*').InstanceId
pnputil /restart-device "$id" | Out-Null; "restarted: $LASTEXITCODE"
$there = $false; $why = ''
for ($i = 0; $i -lt 30 -and -not $there; $i++) { Start-Sleep 1; try { $there = Test-Path %s:\ } catch { $why = "$_" } }
if ($there) { 'BACK' } else { "not there: $why" }`, a.letter), 5*time.Minute).Stdout
	c.Logf("B27: a disk of the array restarted: %s", strings.Join(strings.Fields(out), " "))
	c.Expect(strings.Contains(out, "BACK"), "B27: the array after one of its disks was restarted: %s", out)
	fill("before", 20)
	third := c.Path("b27_added.img")
	c.Must(image.Sparse(third, 384*mib), "making a disk")
	btrtest(c, "adddev", fmt.Sprintf("%s %d", a.letter, c.Attach("b27a", third, harness.DiskOpts{})))
	fill("after", 600)
	try("usage", a.letter)
	a.dismount()
	c.Detach("b27a")
	c.Expect(len(wrong) == 0, "B27: %s", strings.Join(wrong, "\n"))
}
