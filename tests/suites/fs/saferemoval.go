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
		Run:        testSafeRemoval,
		OnlyEnc:    "none",
		OnlyEncWhy: "plain USB disks (F6 covers WinLUKS's)",
		// The harness can't set up NTFS or exFAT on a plain removable disk (Initialize-Disk: "already
		// initialized"), or take one offline. For ext4, E8 and E12 test ejecting its own volumes.
		OnlyFS: "btrfs",
		Title: "\"Safely remove\" of a plain USB disk with the FS mounted: vetoed while a file is open, " +
			"allowed when idle; what was written just before is on the disk; replug reads it back",
	})

	harness.Register(harness.Test{
		ID:         "F23",
		Name:       "polite-unplug",
		Run:        testPoliteUnplug,
		Desktop:    true,
		OnlyEnc:    "none",
		OnlyEncWhy: "a plain NVMe disk (WinLUKS's volumes aren't PnP)",
		OnlyFS:     "btrfs",
		Title: "an NVMe disk hot-unplugged politely (PCIe: Windows asks first) with a Btrfs volume mounted through " +
			"WinBtrfs's own volume device and shown in Explorer: it goes, and what was written is on it",
	})
}

func testSafeRemoval(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 22, 777777)}
	v := c.NewVolume(harness.VolumeSpec{ID: "f22", Size: 128 * MiB, Removable: true})

	copyFiles(c, v, files)

	// This should be vetoed while a file is open, without any effect on the volume.
	holder := c.HoldOpen(v.Path("held.txt"))
	out := c.Eject("f22")

	c.Expect(strings.Contains(out, "EJECT_VETOED"), "safe removal not vetoed with a file open:\n%s", out)
	c.Expect(c.HashFile(v.Path("a.bin")) == files.Hash()["a.bin"], "a.bin unreadable or wrong after the vetoed removal")
	c.Guest.Kill(holder)

	// This should work if nobody is using the volume, and a file written just before without flushing
	// it should be on the disk.
	want := writeLate(c, v, files)

	c.EjectIdle("f22")
	v.Unplug()
	v.HostVerify(want, "held.txt")

	// After attaching the disk again it should be mounted with the same contents.
	v.Insert()
	checkReadBack(c, v, want, "after the replug")

	// Safely remove it again. The harness can't unmount it normally, as removable media can't be taken
	// offline.
	c.EjectIdle("f22")
	v.Unplug()
	v.HostCheck()
}

// testPoliteUnplug tests removing an internal disk. For these, WinBtrfs mounts Btrfs on its own
// volume device, and has a handle for the partition that PnP asks it to close before the disk is
// removed. For NVMe QEMU does a PCIe hot-unplug, which Windows can refuse. In that case the disk
// stays, and Detach gives up after 30 s.
func testPoliteUnplug(c *harness.Ctx) {
	files := image.Files{"a.bin": pattern.Bytes(c.Seed, 23, 555555)}
	v := c.NewVolume(harness.VolumeSpec{ID: "f23", Size: 256 * MiB, NVMe: true})

	copyFiles(c, v, files)

	want := writeLate(c, v, files)

	// Explorer showing a directory shouldn't prevent this, as it closes its handles when told that the
	// disk is about to be removed.
	c.MustRunPS(fmt.Sprintf(`New-Item -ItemType Directory %s | Out-Null`, v.Path("shown")), time.Minute)
	openExplorer(c, v.Letter, "shown")

	if err := c.VM.Detach("f23"); err != nil {
		c.Fatalf("the polite unplug of the disk, with Explorer showing its volume, failed (refused?): %v", err)
	}

	c.Must(c.Guest.WaitDriveGone(v.Letter, 30*time.Second), "after the unplug")

	v.HostVerify(want)

	v.Insert()
	checkReadBack(c, v, want, "after the replug")
	v.Unmount()
}

// writeLate writes late.txt just before the disk is removed, without flushing it. It returns what
// the volume should then contain, i.e. this and files.
func writeLate(c *harness.Ctx, v *harness.Volume, files image.Files) image.Tree {
	late := strings.Repeat("written just before the disk goes. ", 300)

	c.MustRunPS(fmt.Sprintf("[IO.File]::WriteAllText('%s', '%s')", v.Path("late.txt"), late), time.Minute)

	return image.MergeTrees(files.Hash(), image.Files{"late.txt": []byte(late)}.Hash())
}

// checkReadBack checks the hashes of the files on the volume. If one is wrong it logs what was read
// and tries again.
func checkReadBack(c *harness.Ctx, v *harness.Volume, want image.Tree, when string) {
	for _, name := range []string{"a.bin", "late.txt"} {
		got := c.HashFile(v.Path(name))

		if got == want[name] {
			continue
		}

		time.Sleep(5 * time.Second)

		script := fmt.Sprintf(`$p = '%s'; "LEN=$((Get-Item $p).Length)"; "HASH=$((Get-FileHash $p -Algorithm SHA256).Hash.ToLower())"`, v.Path(name))
		again := c.RunPS(script, 2*time.Minute)

		c.Fatalf("%s wrong %s: read %q, want %s; 5 s later:\n%s\n%s", name, when, got, want[name], again.Stdout,
			again.Stderr)
	}
}
