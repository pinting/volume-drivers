// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B7",
		Name:    "btrfs-removal",
		OnlyEnc: "none",
		Run:     testRemoval,
		Reboots: true,
		Title:   "a fixed disk pulled out with Btrfs in use: it comes back with what was flushed; WinBtrfs can be uninstalled after another such removal",
	})
}

const writeFlushedScript = `
$f = [IO.File]::Create('{{l}}:\{{name}}')
$b = New-Object byte[] 1000000
$f.Write($b, 0, $b.Length)
$f.Flush($true)
$f.Close()
Write-VolumeCache {{l}}`

// testRemoval uses a USB disk that isn't removable media: Windows takes it for a fixed disk, and QEMU pulls it out at
// once (an NVMe disk's unplug only asks the guest, which refuses while fsx has its file open).
func testRemoval(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 7300, 3*mib)}
	v := c.NewVolume(harness.VolumeSpec{ID: "b7", Size: 400 * mib, HostFiles: files})
	want := files.Hash()
	want["flushed.bin"] = image.HashBytes(make([]byte, 1000000))

	pullInUse(c, v, "flushed.bin")
	v.HostCheck()
	v.Insert()

	got := c.HashGuestTree(v.Letter + `:\`)

	delete(got, "busy.bin")

	differences := image.CompareTrees(want, got)

	c.Expect(len(differences) == 0,
		"B7: back again, the files differ: %s", report.Head(strings.Join(differences, "; "), 1500))

	pullInUse(c, v, "flushed again.bin")
	v.HostCheck()

	rc, out := c.Run(btrfsfs.UninstallCommand, 10*time.Minute)

	c.Expect(rc == 0, "B7: uninstalling after the removal:\n%s", report.Tail(out, 2000))
	c.Must(c.VM.Reboot(), "rebooting")

	out = c.RunPS(`'SERVICE=' + [bool](Get-Service btrfs -ErrorAction SilentlyContinue)`, time.Minute).Stdout

	c.Expect(strings.Contains(out, "SERVICE=False"), "B7: WinBtrfs is still there: %s", out)
	v.Done()
}

// pullInUse writes and flushes a file, and pulls the disk out while fsx writes to another one.
func pullInUse(c *harness.Ctx, v *harness.Volume, flushed string) {
	c.MustRunPS(renderPS(writeFlushedScript, v.Letter, "name", flushed), 2*time.Minute)

	writer := c.Spawn(fmt.Sprintf("%s fsx %s 1 100000000 16777216 %s",
		c.Tool("fsx.exe"), v.Path("busy.bin"), c.Tool("b7_model.bin")), c.Tool("b7_fsx.txt"))

	time.Sleep(10 * time.Second)
	v.Unplug()
	time.Sleep(15 * time.Second)
	c.Guest.Kill(writer)
}
