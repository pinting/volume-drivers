// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B20",
		Name:    "btrfs-degraded",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     degraded,
		Title: "RAID1, RAID10, RAID5 and RAID6 without one of their disks: not mounted unless it's allowed, then read and written; the disk " +
			"comes back out of date, before the mount or while the volume is in use: nothing old is read, and a scrub brings it up to date",
	})
}

// superblock returns the file system's ID, as WinBtrfs names its registry key, and the last commit that a disk knows of.
func superblock(c *harness.Ctx, img string) (fsid string, generation uint64) {
	f, err := os.Open(img)

	c.Must(err, "opening a disk")

	defer f.Close()

	sb := make([]byte, 0x50)
	_, err = f.ReadAt(sb, partOf+superblockAt)

	c.Must(err, "reading a superblock")

	id := sb[0x20:0x30]

	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), binary.LittleEndian.Uint64(sb[0x48:])
}

func degraded(c *harness.Ctx) {
	for _, r := range redundant {
		if r.disks > 1 {
			withoutADisk(c, r)
		}
	}
}

// degradedArray is an array that is plugged in and mounted with some of its disks, and what should be on it.
type degradedArray struct {
	*array
	key     string // WinBtrfs' settings of the file system
	numbers []int  // Windows' disk numbers, -1: not plugged in
	want    image.Tree
	changes uint64
}

const (
	oldGaps  = 1000 // small files, of which every fourth stays
	smallGap = 12 << 10
)

func withoutADisk(c *harness.Ctx, r raid) {
	a := &degradedArray{array: makeArray(c, r.id("b20"), r.profile, r.disks), want: image.Tree{}}
	fsid, _ := superblock(c, a.images[0])
	a.key = `HKLM:\SYSTEM\CurrentControlSet\Services\btrfs\` + fsid

	c.Defer(func() {
		c.RunPS(fmt.Sprintf(`Remove-ItemProperty '%s' AllowDegraded -ErrorAction SilentlyContinue`, a.key), time.Minute)
	})

	var all []int

	for i := range r.disks {
		a.numbers = append(a.numbers, -1)
		all = append(all, i)
	}

	a.attach(all...)
	a.mount(0)
	a.makeGaps()
	a.change("first")
	a.forget()
	a.expect(a.want, "with all disks")
	a.eject()

	a.attach(all[1:]...)
	time.Sleep(5 * time.Second) // (nothing is to happen)

	out := c.RunPS(fmt.Sprintf(`Test-Path %s:\`, a.letter), time.Minute).Stdout

	c.Expect(strings.Contains(out, "False"), "B20 %s: mounted without a disk, though that isn't allowed", a.profile)
	a.detach()

	a.allow(1)
	a.usedWithoutFirst(all[1:])

	if r.disks == 2 {
		a.oldDiskFirst()
	}

	a.allow(0) // it waits for all of its disks: the old one is the first
	a.attach(all...)
	a.mount(0)
	a.missing(0, "with the old disk back")
	a.expect(a.want, "with the old disk back")
	a.change("third")
	a.forget()
	a.expect(a.want, "written to with the old disk back")
	a.scrubbed("the old disk back")

	a.allow(1)
	a.pulledOut()
	a.eject()

	for _, img := range a.images {
		c.Must(os.Remove(img), "removing an image")
	}
}

func (a *degradedArray) attach(disks ...int) {
	for _, i := range disks {
		a.numbers[i] = a.c.Attach(a.disk(i), a.images[i], harness.DiskOpts{})
	}
}

func (a *degradedArray) mount(by int) {
	a.c.Must(btrfsfs.Btrfs{}.MountOwnVolume(a.c.Guest, a.numbers[by], 1, a.letter), "B20 %s: mounting", a.profile)
}

// detach unplugs all disks that are plugged in.
func (a *degradedArray) detach() {
	for i, n := range a.numbers {
		if n >= 0 {
			a.c.Detach(a.disk(i))

			a.numbers[i] = -1
		}
	}
}

func (a *degradedArray) eject() {
	a.dismount()
	a.detach()
}

// allow sets, from the next mount on, whether the array may be mounted with disks missing.
func (a *degradedArray) allow(degraded int) {
	a.c.MustRunPS(fmt.Sprintf(`if (-not (Test-Path '%[1]s')) { [void](New-Item '%[1]s') }; Set-ItemProperty '%[1]s' AllowDegraded %[2]d -Type DWord`, a.key, degraded), time.Minute)
}

// missing waits until the driver takes so many disks to be missing.
func (a *degradedArray) missing(want int, when string) {
	var out string
	ok := wait.Until(15*time.Second, time.Second, func() bool {
		out = btrtest(a.c, "devices", a.letter)

		return strings.Count(out, "missing=1") == want
	})

	a.c.Expect(ok, "B20 %s, %s: not %d disk(s) missing:\n%s", a.profile, when, want, out)
}

// makeGaps fills stripes and leaves them full of gaps: whatever is written into one keeps a neighbour that was written
// long before, maybe while a disk was away. The stripe gets new parity then, which mustn't be made from what that disk
// still has.
func (a *degradedArray) makeGaps() {
	files := image.Files{}
	name := func(i int) string { return fmt.Sprintf("gaps/%04d.bin", i) }

	for i := range oldGaps {
		files[name(i)] = pattern.Bytes(a.c.Seed, 100000+uint64(i), smallGap)
	}

	putFiles(a.c, a.letter, files, "")
	a.c.MustRunPS(fmt.Sprintf(`for ($i = 0; $i -lt %[2]d; $i++) { if ($i %% 4) { [IO.File]::Delete(('%[1]s:\gaps\{0:d4}.bin' -f $i)) } }
Write-VolumeCache %[1]s -ErrorAction Stop`, a.letter, oldGaps), 5*time.Minute)

	for i := range oldGaps {
		if i%4 != 0 {
			delete(files, name(i))
		}
	}

	maps.Copy(a.want, files.Tree())
}

// change adds a folder of files, some of which fill gaps, and one that takes the place of an old one.
func (a *degradedArray) change(name string) {
	seed, n := a.c.Seed, a.changes
	files := image.Files{"replaced.bin": pattern.Bytes(seed, 8300+n, 2*mib+int(n)*1001)}

	for i := range 20 {
		files[fmt.Sprintf("%s/f%02d.bin", name, i)] = pattern.Bytes(seed, 8320+n*20+uint64(i), 50+i*17001)
	}

	for i := range oldGaps / 8 {
		files[fmt.Sprintf("%s/g%03d.bin", name, i)] = pattern.Bytes(seed, 9000+n*oldGaps+uint64(i), smallGap)
	}

	a.changes++

	putFiles(a.c, a.letter, files, "")
	maps.Copy(a.want, files.Tree())
}

func (a *degradedArray) delete(name string) {
	a.c.MustRunPS(fmt.Sprintf(`[IO.File]::Delete('%s:\%s'); Write-VolumeCache %[1]s`, a.letter, strings.ReplaceAll(name, "/", `\`)), time.Minute)
	delete(a.want, name)
}

// usedWithoutFirst reads and writes with all disks but the first, which is out of date from then on.
func (a *degradedArray) usedWithoutFirst(others []int) {
	c := a.c

	a.attach(others...)
	a.mount(1)
	a.missing(1, "without a disk")
	a.expect(a.want, "without a disk")
	a.change("second")
	a.delete("first/f03.bin")

	for range 5 { // (it has to be well ahead of the other disk)
		c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\ahead', 'x'); Write-VolumeCache %[1]s; [IO.File]::Delete('%[1]s:\ahead'); Write-VolumeCache %[1]s`, a.letter), time.Minute)
	}

	a.forget()
	a.missing(1, "mounted again without a disk")
	a.expect(a.want, "written to without a disk")
	a.eject()

	_, old := superblock(c, a.images[0])
	_, now := superblock(c, a.images[1])

	c.Expect(old < now, "B20 %s: the disk that was gone knows of commit %d, the others of %d", a.profile, old, now)
}

// oldDiskFirst plugs in the old disk of two first, which is mounted alone. The one that knows more mustn't be taken
// for a part of that.
func (a *degradedArray) oldDiskFirst() {
	c := a.c
	_, before := superblock(c, a.images[1])

	a.attach(0)
	a.mount(0)
	a.attach(1)
	time.Sleep(3 * time.Second) // (nothing is to happen)
	a.missing(1, "the old disk mounted first")
	c.Expect(strings.TrimSpace(c.RunPS(fmt.Sprintf(`Test-Path %s:\second`, a.letter), time.Minute).Stdout) == "False", "B20 %s: the old disk has the new files", a.profile)
	a.eject()

	_, after := superblock(c, a.images[1])

	c.Expect(after == before, "B20 %s: the disk with the new files was written to, with commit %d over %d", a.profile, after, before)
}

// pulledOut pulls a disk out and plugs it in again under a volume in use.
func (a *degradedArray) pulledOut() {
	a.forget()
	a.c.Detach(a.disk(0))

	a.numbers[0] = -1

	a.missing(1, "a disk pulled out")
	a.change("fourth")
	a.delete("second/f05.bin")
	a.expect(a.want, "a disk pulled out")
	a.attach(0)
	a.missing(0, "a disk plugged in again")
	a.expect(a.want, "a disk plugged in again")
	a.change("fifth")
	a.scrubbed("a disk plugged in again")
}

// scrubbed has a scrub bring the old disk up to date.
func (a *degradedArray) scrubbed(when string) {
	a.c.Logf("B20 %s, %s: %s", a.profile, when, lastLines(btrtest(a.c, "scrub", a.letter), 2))
	expectClean(a.c, a.letter, a.profile+", "+when+", after a scrub")
	a.forget()
	a.expect(a.want, when+", after a scrub")
}
