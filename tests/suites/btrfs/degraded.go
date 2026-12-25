// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B20",
		Name:    "btrfs-degraded",
		OnlyEnc: "none",
		Run:     testDegraded,
		Title: "RAID1, RAID10, RAID5 and RAID6 without one of their disks: not mounted unless it's allowed, then read and written; the disk " +
			"comes back out of date, before the mount or while the volume is in use: nothing old is read, and a scrub brings it up to date",
	})
}

const (
	oldGaps = 1000 // small files, of which every fourth stays
	gapSize = 12 << 10
)

// degradedArray is an array that is plugged in and mounted with some of its disks, and what should be on it.
type degradedArray struct {
	*array
	key     string // WinBtrfs' settings of the file system
	numbers []int  // Windows' disk numbers, -1: not plugged in
	want    image.Tree
	changes uint64
}

func testDegraded(c *harness.Ctx) {
	for _, r := range redundant {
		if r.disks > 1 {
			newDegradedArray(c, r).check()
		}
	}
}

// newDegradedArray makes an array of which no disk is plugged in yet.
func newDegradedArray(c *harness.Ctx, r raid) *degradedArray {
	a := &degradedArray{
		array: createArray(c, r.getID("b20"), r.profile, r.disks),
		want:  image.Tree{},
	}

	fsid, _ := readSuperblock(c, a.images[0])
	a.key = `HKLM:\SYSTEM\CurrentControlSet\Services\btrfs\` + fsid

	for range r.disks {
		a.numbers = append(a.numbers, -1)
	}

	c.Defer(func() {
		c.RunPS("Remove-ItemProperty '"+a.key+"' AllowDegraded -ErrorAction SilentlyContinue", time.Minute)
	})

	return a
}

// readSuperblock returns the file system's ID, as WinBtrfs names its registry key, and the last commit that a disk
// knows of.
func readSuperblock(c *harness.Ctx, img string) (string, uint64) {
	superblock, err := image.ReadAt(img, partOf+superblockAt, 0x50)

	c.Must(err, "reading a superblock")

	id := superblock[0x20:0x30]
	name := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])

	return name, binary.LittleEndian.Uint64(superblock[0x48:])
}

func (a *degradedArray) check() {
	var all []int

	for i := range a.images {
		all = append(all, i)
	}

	a.attach(all...)
	a.mount(0)
	a.makeGaps()
	a.addFolder("first")
	a.remount()
	a.checkFiles(a.want, "with all disks")
	a.eject()
	a.checkNotAllowed(all[1:])
	a.allowDegraded(1)
	a.checkWithoutFirst(all[1:])

	if len(a.images) == 2 {
		a.checkOldDiskFirst()
	}

	a.checkOldDiskBack(all)
	a.allowDegraded(1)
	a.checkPulledOut()
	a.eject()

	for _, img := range a.images {
		a.c.Must(os.Remove(img), "removing an image")
	}
}

func (a *degradedArray) attach(disks ...int) {
	for _, i := range disks {
		a.numbers[i] = a.c.Attach(a.getDiskID(i), a.images[i], harness.DiskOpts{})
	}
}

func (a *degradedArray) mount(by int) {
	err := btrfsfs.Btrfs{}.MountOwnVolume(a.c.Guest, a.numbers[by], 1, a.letter)

	a.c.Must(err, "B20 %s: mounting", a.profile)
}

// detachAll unplugs all disks that are plugged in.
func (a *degradedArray) detachAll() {
	for i, number := range a.numbers {
		if number >= 0 {
			a.c.Detach(a.getDiskID(i))

			a.numbers[i] = -1
		}
	}
}

func (a *degradedArray) eject() {
	a.dismount()
	a.detachAll()
}

// allowDegraded sets, from the next mount on, whether the array may be mounted with disks missing.
func (a *degradedArray) allowDegraded(allowed int) {
	a.c.MustRunPS(harness.RenderPS(`if (-not (Test-Path '{{key}}')) { [void](New-Item '{{key}}') }
Set-ItemProperty '{{key}}' AllowDegraded {{allowed}} -Type DWord`, map[string]string{
		"key":     a.key,
		"allowed": strconv.Itoa(allowed),
	}), time.Minute)
}

// waitMissing waits until the driver takes so many disks to be missing.
func (a *degradedArray) waitMissing(want int, when string) {
	var out string

	ok := wait.Until(15*time.Second, time.Second, func() bool {
		out = runTool(a.c, "devices", a.letter)

		return strings.Count(out, "missing=1") == want
	})

	a.c.Expect(ok, "B20 %s, %s: not %d disk(s) missing:\n%s", a.profile, when, want, out)
}

const deleteGapsScript = `
for ($i = 0; $i -lt {{n}}; $i++) {
    if ($i % 4) { [IO.File]::Delete(('{{l}}:\gaps\{0:d4}.bin' -f $i)) }
}
Write-VolumeCache {{l}} -ErrorAction Stop`

// makeGaps fills stripes and leaves them full of gaps: whatever is written into one keeps a neighbour that was written
// long before, maybe while a disk was away. The stripe gets new parity then, which mustn't be made from what that disk
// still has.
func (a *degradedArray) makeGaps() {
	all, left := image.Files{}, image.Files{}

	for i := range oldGaps {
		name := fmt.Sprintf("gaps/%04d.bin", i)
		all[name] = pattern.Bytes(a.c.Seed, 100000+uint64(i), gapSize)

		if i%4 == 0 {
			left[name] = all[name]
		}
	}

	putFiles(a.c, a.letter, all, "")
	a.c.MustRunPS(renderPS(deleteGapsScript, a.letter, "n", oldGaps), 5*time.Minute)
	maps.Copy(a.want, left.Hash())
}

// addFolder adds a folder of files, some of which fill gaps, and one that takes the place of an old one.
func (a *degradedArray) addFolder(name string) {
	seed, n := a.c.Seed, a.changes
	files := image.Files{"replaced.bin": pattern.Bytes(seed, 8300+n, 2*mib+int(n)*1001)}

	for i := range 20 {
		files[fmt.Sprintf("%s/f%02d.bin", name, i)] = pattern.Bytes(seed, 8320+n*20+uint64(i), 50+i*17001)
	}

	for i := range oldGaps / 8 {
		files[fmt.Sprintf("%s/g%03d.bin", name, i)] = pattern.Bytes(seed, 9000+n*oldGaps+uint64(i), gapSize)
	}

	a.changes++

	putFiles(a.c, a.letter, files, "")
	maps.Copy(a.want, files.Hash())
}

func (a *degradedArray) deleteFile(name string) {
	script := renderPS(`[IO.File]::Delete('{{l}}:\{{name}}'); Write-VolumeCache {{l}}`, a.letter,
		"name", strings.ReplaceAll(name, "/", `\`))

	a.c.MustRunPS(script, time.Minute)
	delete(a.want, name)
}

// checkNotAllowed: without a disk it isn't mounted unless that is allowed.
func (a *degradedArray) checkNotAllowed(others []int) {
	a.attach(others...)
	time.Sleep(5 * time.Second) // (nothing is to happen)

	out := a.c.RunPS(renderPS(`Test-Path {{l}}:\`, a.letter), time.Minute).Stdout

	a.c.Expect(strings.Contains(out, "False"),
		"B20 %s: mounted without a disk, though that isn't allowed", a.profile)

	a.detachAll()
}

const commitTwiceScript = `
[IO.File]::WriteAllText('{{l}}:\ahead', 'x')
Write-VolumeCache {{l}}
[IO.File]::Delete('{{l}}:\ahead')
Write-VolumeCache {{l}}`

// checkWithoutFirst reads and writes with all disks but the first, which is out of date from then on.
func (a *degradedArray) checkWithoutFirst(others []int) {
	a.attach(others...)
	a.mount(1)
	a.waitMissing(1, "without a disk")
	a.checkFiles(a.want, "without a disk")
	a.addFolder("second")
	a.deleteFile("first/f03.bin")

	for range 5 { // (it has to be well ahead of the other disk)
		a.c.MustRunPS(renderPS(commitTwiceScript, a.letter), time.Minute)
	}

	a.remount()
	a.waitMissing(1, "mounted again without a disk")
	a.checkFiles(a.want, "written to without a disk")
	a.eject()

	_, old := readSuperblock(a.c, a.images[0])
	_, now := readSuperblock(a.c, a.images[1])

	a.c.Expect(old < now,
		"B20 %s: the disk that was gone knows of commit %d, the others of %d", a.profile, old, now)
}

// checkOldDiskFirst plugs in the old disk of two first, which is mounted alone. The one that knows more mustn't be
// taken for a part of that.
func (a *degradedArray) checkOldDiskFirst() {
	_, before := readSuperblock(a.c, a.images[1])

	a.attach(0)
	a.mount(0)
	a.attach(1)
	time.Sleep(3 * time.Second) // (nothing is to happen)
	a.waitMissing(1, "the old disk mounted first")

	out := a.c.RunPS(renderPS(`Test-Path {{l}}:\second`, a.letter), time.Minute).Stdout

	a.c.Expect(strings.TrimSpace(out) == "False", "B20 %s: the old disk has the new files", a.profile)
	a.eject()

	_, after := readSuperblock(a.c, a.images[1])

	a.c.Expect(after == before,
		"B20 %s: the disk with the new files was written to, with commit %d over %d", a.profile, after, before)
}

// checkOldDiskBack mounts it with all of its disks again, the old one first. It isn't allowed to do without one now, so
// it waits for all of them.
func (a *degradedArray) checkOldDiskBack(all []int) {
	a.allowDegraded(0)
	a.attach(all...)
	a.mount(0)
	a.waitMissing(0, "with the old disk back")
	a.checkFiles(a.want, "with the old disk back")
	a.addFolder("third")
	a.remount()
	a.checkFiles(a.want, "written to with the old disk back")
	a.checkScrub("the old disk back")
}

// checkPulledOut pulls a disk out and plugs it in again under a volume in use.
func (a *degradedArray) checkPulledOut() {
	a.remount()
	a.c.Detach(a.getDiskID(0))

	a.numbers[0] = -1

	a.waitMissing(1, "a disk pulled out")
	a.addFolder("fourth")
	a.deleteFile("second/f05.bin")
	a.checkFiles(a.want, "a disk pulled out")
	a.attach(0)
	a.waitMissing(0, "a disk plugged in again")
	a.checkFiles(a.want, "a disk plugged in again")
	a.addFolder("fifth")
	a.checkScrub("a disk plugged in again")
}

// checkScrub has a scrub bring the old disk up to date.
func (a *degradedArray) checkScrub(when string) {
	a.c.Logf("B20 %s, %s: %s", a.profile, when, getLastLines(runTool(a.c, "scrub", a.letter), 2))
	checkClean(a.c, a.letter, a.profile+", "+when+", after a scrub")
	a.remount()
	a.checkFiles(a.want, when+", after a scrub")
}
