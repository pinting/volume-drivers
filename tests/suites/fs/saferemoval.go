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
		// The harness can't set NTFS or exFAT up on a removable plain disk (Initialize-Disk: "already
		// initialized"), nor take one offline; ext4's own volumes are ejected in E8 and E12.
		OnlyFS: "btrfs",
		Title: "\"Safely remove\" of a plain USB disk with the FS mounted: vetoed while a file is open, " +
			"allowed when idle; what was written just before is on the disk; replug reads it back",
	})
	harness.Register(harness.Test{
		ID:         "F23",
		Name:       "polite-unplug",
		Run:        politeUnplug,
		OnlyEnc:    "none",
		OnlyEncWhy: "a plain NVMe disk (WinLUKS's volumes aren't PnP)",
		OnlyFS:     "btrfs",
		Title: "an NVMe disk hot-unplugged politely (PCIe: Windows asks first) with a Btrfs volume mounted through " +
			"WinBtrfs's own volume device and shown in Explorer: it goes, and what was written is on it",
	})
}

func safeRemoval(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 22, 777777)}
	v := c.NewVolume(harness.VolumeSpec{ID: "f22", Size: 128 * MiB, Removable: true})
	putFiles(c, v, files)

	// vetoed while a file is open; the volume stays as it was
	holder, err := c.G.HoldOpen(v.Path("held.txt"), 10*time.Minute)
	c.Must(err, "holding a file open")
	out := c.Eject("f22")
	c.Expect(strings.Contains(out, "EJECT_VETOED"), "safe removal not vetoed with a file open:\n%s", out)
	c.Expect(c.SHA(v.Path("a.bin")) == files.Tree()["a.bin"], "a.bin unreadable or wrong after the vetoed removal")
	c.G.Kill(holder)
	time.Sleep(3 * time.Second)

	// idle: allowed, and a file written just before (not flushed) is on the disk
	want := writeLate(c, v, files)
	c.EjectIdle("f22")
	time.Sleep(3 * time.Second)
	v.Unplug()
	v.HostVerify(want, "held.txt")

	// replugged, it mounts and reads back
	v.Plug()
	v.Mount()
	expectReadBack(c, v, want, "after the replug")

	// and is safely removed again (removable media can't be taken offline, the harness's unmount)
	time.Sleep(3 * time.Second)
	c.EjectIdle("f22")
	time.Sleep(3 * time.Second)
	v.Unplug()
	v.HostCheck()
}

// WinBtrfs mounts an internal disk's Btrfs on a volume device of its own and reads the partition through a
// handle of its own, which PnP asks it to close when the disk is to go. QEMU's NVMe unplug is a PCIe
// hot-unplug that Windows may refuse (it then stays, and Detach gives up after 30 s).
func politeUnplug(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 23, 555555)}
	v := c.NewVolume(harness.VolumeSpec{ID: "f23", Size: 256 * MiB, NVMe: true})
	putFiles(c, v, files)
	want := writeLate(c, v, files)

	// Explorer showing a folder doesn't stand in the way: told that the disk is to go, it closes its handles
	c.MustPS(fmt.Sprintf(`New-Item -ItemType Directory %s | Out-Null`, v.Path("shown")), time.Minute)
	explorerOn(c, v.Letter, "shown")
	time.Sleep(3 * time.Second)

	err := c.VM.Detach("f23")
	c.Expect(err == nil, "the polite unplug of the disk, with Explorer showing its volume, failed (refused?): %v", err)
	if err != nil {
		return
	}
	c.Must(c.G.WaitDriveGone(v.Letter, 30*time.Second), "after the unplug")

	v.HostVerify(want)

	v.Plug()
	v.Mount()
	expectReadBack(c, v, want, "after the replug")
	v.Unmount()
}

// writeLate writes late.txt just before the disk goes (nobody flushes it); returns what the volume
// has to hold then: it and files.
func writeLate(c *harness.Ctx, v *harness.Volume, files image.Files) image.Tree {
	late := strings.Repeat("written just before the disk goes. ", 300)
	c.MustPS(fmt.Sprintf("[IO.File]::WriteAllText('%s', '%s')", v.Path("late.txt"), late), time.Minute)
	return image.Merge(files.Tree(), image.Files{"late.txt": []byte(late)}.Tree())
}

// expectReadBack hashes the files on the volume; on a mismatch it says what was read, and reads again.
func expectReadBack(c *harness.Ctx, v *harness.Volume, want image.Tree, when string) {
	for _, name := range []string{"a.bin", "late.txt"} {
		got := c.SHA(v.Path(name))
		if got == want[name] {
			continue
		}
		time.Sleep(5 * time.Second)
		again := c.PS(fmt.Sprintf(`$p = '%s'; "LEN=$((Get-Item $p).Length)"; "HASH=$((Get-FileHash $p -Algorithm SHA256).Hash.ToLower())"`, v.Path(name)), 2*time.Minute)
		c.Expect(false, "%s wrong %s: read %q, want %s; 5 s later:\n%s\n%s", name, when, got, want[name], again.Stdout, again.Stderr)
	}
}
