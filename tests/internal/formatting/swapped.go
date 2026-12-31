// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package formatting

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

// CheckSwapped answers the program's question only after the device it asked about has been
// replaced by another one with the same name, or used for something else. Neither may be formatted.
func CheckSwapped(c *harness.Ctx, tool Tool) {
	args := func(device string) string { return tool.command + device }

	if tool.fs == "" {
		key := c.Path("swapped.key")

		c.Must(os.WriteFile(key, []byte(passphrase), 0o644), "writing the key file")
		c.Push(key)

		args = func(device string) string { return tool.command + device + " --key-file " + c.Tool("swapped.key") }
	}

	checkSwappedDisk(c, tool, args)
	checkMovedLetter(c, tool, args)
	checkOpenedVolume(c, tool, args)
	checkOpenedContainer(c, tool, args)
	checkNewPartition(c, tool, args)
}

// checkSwappedDisk unplugs the disk and plugs in another one, which gets the same number.
func checkSwappedDisk(c *harness.Ctx, tool Tool, args func(device string) string) {
	create := func(name string, stream uint64) string {
		old, path := c.Path(name+".old"), c.Path(name+".disk")

		defer os.Remove(old)

		c.Must(os.WriteFile(old, pattern.Bytes(c.Seed, stream, targetSize), 0o644), "writing old data")

		_, err := image.CreateMBRDisk(path, []image.Part{{Source: old, Size: targetSize, MBR: 0x83}}, targetSize+2*mib, sector)

		c.Must(err, "creating the disk")

		return path
	}

	first, second := create("first", 291), create("second", 292)
	number := c.Attach("first", first, harness.DiskOpts{})

	var (
		other  int
		others *outside
	)

	rc, out := c.RunAnsweringAfter(tool.program, args(fmt.Sprintf("disk%dp1", number)), func() {
		c.Detach("first")

		other = c.Attach("second", second, harness.DiskOpts{})
		others = rememberOutside(c, second, region{})
	})

	c.Logf("%s asked about disk%dp1, which was replaced by disk%dp1: exit code %d, %s", tool.Name, number, other, rc, strings.Join(strings.Fields(out), " "))
	others.check(c, "a disk plugged in while "+tool.Name+" was asking")
	c.Expect(rc != 0, "%s says that it has formatted a disk that was unplugged:\n%s", tool.Name, out)
	c.Detach("second")
	others.check(c, "a disk plugged in while "+tool.Name+" was asking, after unplugging it")
	c.Must(os.Remove(first), "removing the first disk")
	c.Must(os.Remove(second), "removing the second disk")
}

// checkMovedLetter gives the drive letter to another volume.
func checkMovedLetter(c *harness.Ctx, tool Tool, args func(device string) string) {
	ntfs, err := fs.Lookup("ntfs")

	c.Must(err, "file system")

	files := image.Files{"keep.bin": pattern.Bytes(c.Seed, 293, 5*mib)}
	letter, path := c.NextLetter(), c.Path("letters.disk")

	var parts []image.Part

	for i, contents := range []image.Files{{"old.txt": []byte("old")}, files} {
		img := c.Path(fmt.Sprintf("letter%d.img", i))

		defer os.Remove(img)

		c.Must(ntfs.Mkfs(img, targetSize, fmt.Sprintf("LETTER%d", i), sector, contents), "making NTFS")

		parts = append(parts, image.Part{Source: img, Size: targetSize, MBR: 0x07})
	}

	offsets, err := image.CreateMBRDisk(path, parts, 2*targetSize+2*mib, sector)

	c.Must(err, "creating the disk")

	disk := c.Attach("letters", path, harness.DiskOpts{})
	from, to := findNumber(c, disk, offsets[0]), findNumber(c, disk, offsets[1])

	c.MustRunPS(fmt.Sprintf("$ErrorActionPreference = 'Stop'\nSet-Partition -DiskNumber %d -PartitionNumber %d -NewDriveLetter %s", disk, from, letter), time.Minute)
	c.Must(c.Guest.WaitDrive(letter, time.Minute), "mounting the first volume")

	rc, out := c.RunAnsweringAfter(tool.program, args(letter+":"), func() {
		c.MustRunPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Remove-PartitionAccessPath -DiskNumber %[1]d -PartitionNumber %[2]d -AccessPath %[4]s:
Set-Partition -DiskNumber %[1]d -PartitionNumber %[3]d -NewDriveLetter %[4]s`, disk, from, to, letter), time.Minute)
		c.Must(c.Guest.WaitDrive(letter, time.Minute), "moving the drive letter")
	})

	c.Logf("%s asked about %s:, which became the letter of another volume: exit code %d, %s", tool.Name, letter, rc, strings.Join(strings.Fields(out), " "))

	got := c.HashGuestTree(letter + `:\`)

	c.Expect(got["keep.bin"] == files.Hash()["keep.bin"], "the volume that got the letter %s: while %s was asking has other files now: %v", letter, tool.Name, got)
	eject(c, "letters")

	img := c.Path("other.img")

	defer os.Remove(img)

	c.Must(image.CopyRegion(path, offsets[1], img, 0, targetSize, true), "copying the partition")
	checkFS(c, ntfs, img, "the volume that got the drive letter")
	c.Must(os.Remove(path), "removing the disk")
}

// checkOpenedVolume opens a file on the volume while the program is asking.
func checkOpenedVolume(c *harness.Ctx, tool Tool, args func(device string) string) {
	ntfs, err := fs.Lookup("ntfs")

	c.Must(err, "file system")

	files := image.Files{"keep.bin": pattern.Bytes(c.Seed, 294, 5*mib)}
	img, path, letter := c.Path("opened.img"), c.Path("opened.disk"), c.NextLetter()

	defer os.Remove(img)

	c.Must(ntfs.Mkfs(img, targetSize, "OPEN\rED", sector, files), "making NTFS")

	offsets, err := image.CreateMBRDisk(path, []image.Part{{Source: img, Size: targetSize, MBR: 0x07}}, targetSize+2*mib, sector)

	c.Must(err, "creating the disk")

	disk := c.Attach("opened", path, harness.DiskOpts{})

	c.MustRunPS(fmt.Sprintf("$ErrorActionPreference = 'Stop'\nSet-Partition -DiskNumber %d -PartitionNumber %d -NewDriveLetter %s",
		disk, findNumber(c, disk, offsets[0]), letter), time.Minute)
	c.Must(c.Guest.WaitDrive(letter, time.Minute), "mounting the volume")

	var holder int

	rc, out := c.RunAnsweringAfter(tool.program, args(letter+":"), func() {
		holder = c.HoldFile(letter + `:\keep.bin`)
	})

	c.Expect(rc != 0 && strings.Contains(out, "in use"), "%s after a program has opened a file while it was asking: exit code %d:\n%s", tool.Name, rc, out)
	c.Guest.Kill(holder)
	c.Must(c.Guest.WaitExit(holder, time.Minute), "waiting for the program to end")

	got := c.HashGuestTree(letter + `:\`)

	c.Expect(got["keep.bin"] == files.Hash()["keep.bin"], "%s has changed a volume that it refused: %v", tool.Name, got)
	eject(c, "opened")
	c.Must(os.Remove(img), "removing the image")
	c.Must(image.CopyRegion(path, offsets[0], img, 0, targetSize, true), "copying the partition")
	checkFS(c, ntfs, img, "the volume with the open file")

	// the same volume, with nobody using it
	disk = c.Attach("opened", path, harness.DiskOpts{})
	rc, out = c.RunAnsweringAfter(tool.program, args(fmt.Sprintf("disk%dp%d", disk, findNumber(c, disk, offsets[0]))), func() {})

	c.Expect(rc == 0, "%s on an NTFS volume: exit code %d:\n%s", tool.Name, rc, out)
	// a carriage return would hide the start of the line, which says what is going to be lost
	c.Expect(strings.Contains(out, "OPEN?ED"), "%s: the volume's name isn't shown with a question mark: %q", tool.Name, out)
	eject(c, "opened")
	tool.checkResult(c, path, offsets[0], targetSize)
	c.Must(os.Remove(path), "removing the disk")
}

// checkOpenedContainer opens the LUKS container on the device while the program is asking.
func checkOpenedContainer(c *harness.Ctx, tool Tool, args func(device string) string) {
	container := c.CreatePatternContainer("asked", luks.Default(), targetSize, c.Seed)
	disk := c.Attach("asked", container.Path, harness.DiskOpts{})
	others := rememberOutside(c, container.Path, region{})

	var (
		opened int
		reply  string
	)

	rc, out := c.RunAnsweringAfter(tool.program, args(fmt.Sprintf("disk%d", disk)), func() {
		pass := harness.Passphrase
		opened, reply = c.Winluks(fmt.Sprintf("open disk%d --no-letter", disk), vm.WinluksOpts{Passphrase: &pass})
	})

	c.Logf("opening the container while %s was asking: exit code %d, %s; then %s: exit code %d, %s", tool.Name, opened,
		strings.TrimSpace(reply), tool.Name, rc, strings.Join(strings.Fields(out), " "))

	if opened == 0 {
		c.Expect(rc != 0, "%s has formatted a disk whose container was opened while it was asking:\n%s", tool.Name, out)
		others.check(c, "the container that was opened while "+tool.Name+" was asking")
		c.Winluks("close --all", vm.WinluksOpts{})
	}

	c.MustRunPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", disk), time.Minute)
	c.Detach("asked")
	c.Must(os.Remove(container.Path), "removing the disk")
}

// checkNewPartition creates a volume on the empty disk that the program is asking about.
func checkNewPartition(c *harness.Ctx, tool Tool, args func(device string) string) {
	path, letter := c.Path("empty.disk"), c.NextLetter()

	c.Must(image.CreateSparse(path, 2*targetSize), "creating the disk")

	disk := c.Attach("empty", path, harness.DiskOpts{})

	rc, out := c.RunAnsweringAfter(tool.program, args(fmt.Sprintf("disk%d", disk)), func() {
		c.MustRunPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Initialize-Disk %[1]d -PartitionStyle GPT
New-Partition -DiskNumber %[1]d -UseMaximumSize -DriveLetter %[2]s | Out-Null
Format-Volume -DriveLetter %[2]s -FileSystem NTFS -Confirm:$false | Out-Null
Set-Content %[2]s:\new.txt 'new'
Write-VolumeCache %[2]s`, disk, letter), 2*time.Minute)
	})

	c.Logf("%s asked about disk%d, which got a partition: exit code %d, %s", tool.Name, disk, rc, strings.Join(strings.Fields(out), " "))
	c.Expect(rc != 0, "%s has formatted a disk that got a partition while it was asking:\n%s", tool.Name, out)
	c.EjectIdle("empty")
	c.Detach("empty")
	c.Attach("empty", path, harness.DiskOpts{})

	got := strings.TrimSpace(c.RunPS(`foreach ($i in 1..20) { $f = Get-Volume | Where-Object DriveLetter | ForEach-Object { "$($_.DriveLetter):\new.txt" } | Where-Object { Test-Path $_ }; if ($f) { Get-Content $f; break }; Start-Sleep 1 }`, 2*time.Minute).Stdout)

	c.Expect(got == "new", "the partition that was made while %s was asking is gone: %q", tool.Name, got)
	c.EjectIdle("empty")
	c.Detach("empty")
	c.Must(os.Remove(path), "removing the disk")
}
