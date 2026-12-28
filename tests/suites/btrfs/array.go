// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

// raid is a profile that keeps everything readable while some of its disks fail.
type raid struct {
	profile string
	disks   int
	faulty  int // of the disks, so many may fail at once
}

// redundant are those profiles; with dup, one of the two copies on the only disk may fail.
var redundant = []raid{
	{profile: "dup", disks: 1, faulty: 1},
	{profile: "raid1", disks: 2, faulty: 1},
	{profile: "raid10", disks: 4, faulty: 1},
	{profile: "raid5", disks: 3, faulty: 1},
	{profile: "raid6", disks: 4, faulty: 2},
}

// getID makes a short name for an array of the profile: b16dup, b165.
func (r raid) getID(test string) string {
	return test + strings.TrimPrefix(r.profile, "raid")
}

// array is one file system on several disks, each behind a server that can make it fail.
type array struct {
	c       *harness.Ctx
	id      string
	profile string
	letter  string
	images  []string
	disks   []*nbdcache.Server
}

const (
	arrayDisk = 512 * mib // of each disk's partition
	partOf    = mib       // where the file system starts on each disk
)

// newArray makes an array whose disks are behind servers, plugs them in and mounts it.
func newArray(c *harness.Ctx, id, profile string, disks int) *array {
	a := createArray(c, id, profile, disks)

	var numbers []int

	for i, img := range a.images {
		a.disks = append(a.disks, c.CacheDisk(a.getDiskID(i), img, 512))
		numbers = append(numbers, c.Attach(a.getDiskID(i), img, harness.DiskOpts{Cache: a.disks[i]}))
	}

	c.Must(btrfsfs.Btrfs{}.MountOwnVolume(c.Guest, numbers[0], 1, a.letter), "mounting %s", a.profile)

	return a
}

// createArray makes the images of its disks only.
func createArray(c *harness.Ctx, id, profile string, disks int) *array {
	a := &array{c: c, id: id, profile: profile, letter: c.NextLetter()}

	var parts []string

	for i := range disks {
		parts = append(parts, c.Path(fmt.Sprintf("%s_part%d.img", id, i)))

		defer os.Remove(parts[i])
	}

	c.Must(btrfsfs.MkfsArray(parts, arrayDisk, strings.ToUpper(id), profile), "making the file system")

	for i, source := range parts {
		img := c.Path(fmt.Sprintf("%s_disk%d.img", id, i))
		part := image.Part{Source: source, Size: arrayDisk, MBR: 0x83}
		_, err := image.CreateMBRDisk(img, []image.Part{part}, arrayDisk+2*mib, 512)

		c.Must(err, "making disk %d", i)

		a.images = append(a.images, img)
	}

	return a
}

func (a *array) getDiskID(i int) string {
	return fmt.Sprintf("%sd%d", a.id, i)
}

const remountScript = `
Write-VolumeCache {{l}} -ErrorAction Stop
fsutil volume dismount {{l}}: | Out-Null
if ($LASTEXITCODE) { throw "dismounting: $LASTEXITCODE" }
` + waitVolumeScript

// remount has the driver read everything from the disks again: the volume is dismounted, and mounted by the next
// access.
func (a *array) remount() {
	a.c.MustRunPS(renderPS(remountScript, a.letter), 5*time.Minute)
}

// remountFailed is forget for a volume that has turned read-only, which can't be flushed.
func (a *array) remountFailed() {
	a.c.RunPS(renderPS(`fsutil volume dismount {{l}}:`, a.letter), 2*time.Minute)
	waitVolume(a.c, a.letter)
}

func (a *array) dismount() {
	a.c.MustRunPS(renderPS(`Write-VolumeCache {{l}} -ErrorAction Stop
fsutil volume dismount {{l}}: | Out-Null
mountvol {{l}}: /D`, a.letter), 5*time.Minute)
}

// removeDisk unplugs one of the disks for good and deletes its image.
func (a *array) removeDisk(i int) {
	a.c.Detach(a.getDiskID(i))

	if a.disks != nil {
		a.disks[i].Stop()
	}

	a.c.Must(os.Remove(a.images[i]), "removing an image")
}

func (a *array) finish() {
	a.dismount()

	for i := range a.images {
		a.removeDisk(i)
	}
}

// copyMedium copies the file system that a disk itself holds, whatever Windows has in its memory. The caller deletes
// it.
func (a *array) copyMedium(i int) string {
	disk, fs := a.c.Path(a.id+"_medium.img"), a.c.Path(fmt.Sprintf("%s_fs%d.img", a.id, i))

	defer os.Remove(disk)

	a.c.Must(a.disks[i].CopyMedium(disk), "copying disk %d", i)
	a.c.Must(image.CopyRegion(disk, partOf, fs, 0, arrayDisk, true), "copying the file system")

	return fs
}

// readChunks reads the chunk tree from the disks.
func (a *array) readChunks() []btrfsfs.Chunk {
	var devices []string

	for i := range a.disks {
		devices = append(devices, a.copyMedium(i))

		defer os.Remove(devices[i])
	}

	return readChunks(a.c, devices...)
}

// findCopies returns, for a file system on one disk with one or two copies of everything, where on the disk the first
// ones and the second ones are: those of the chunks whose type (METADATA|DUP, say) contains kind.
func (a *array) findCopies(kind string) [2][]nbdcache.Range {
	var sides [2][]nbdcache.Range

	for _, chunk := range a.readChunks() {
		if !strings.Contains(chunk.Kind, kind) {
			continue
		}

		for i, stripe := range chunk.Stripes {
			start := partOf + stripe.Start
			sides[i] = append(sides[i], nbdcache.Range{Start: start, End: start + chunk.Length})
		}
	}

	first, second := len(sides[0]), len(sides[1])

	a.c.Expect(first > 0 && (second == 0 || second == first), "chunks with one and two copies: %v", sides)

	return sides
}

// failDisks has as many disks as may fail at once refuse all reads, the first of them disk i.
func (a *array) failDisks(i, faulty int) {
	for k := range faulty {
		a.disks[(i+k)%len(a.disks)].FailReads(listUnreadable()...)
	}
}

// listUnreadable is what an unreadable disk can't read: all but its first MiB, with the superblock, and that one's
// copy, with no more than the 64 KiB that Btrfs keeps free there: a file's data in a wider gap could be read.
func listUnreadable() []nbdcache.Range {
	return []nbdcache.Range{
		{Start: partOf + mib, End: partOf + superblock2},
		{Start: partOf + superblock2 + 64<<10, End: partOf + arrayDisk},
	}
}

// repairDisks has all disks read again.
func (a *array) repairDisks() {
	for _, d := range a.disks {
		d.FailReads()
	}
}

func (a *array) countFailedReads() int {
	count := 0

	for _, d := range a.disks {
		count += d.Stats().FailedReads
	}

	return count
}

// createNoCOW makes a folder for files without copy on write and without checksums.
func (a *array) createNoCOW(name string) {
	script := renderPS(`New-Item -ItemType Directory '{{l}}:\{{name}}' | Out-Null`, a.letter, "name", name)

	a.c.MustRunPS(script, time.Minute)
	runTool(a.c, "nocow", a.letter+`:\`+name)
}

func (a *array) checkFiles(want image.Tree, when string) {
	checkFiles(a.c, a.letter, want, a.profile+", "+when)
}
