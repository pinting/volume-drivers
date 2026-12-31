// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

// raid is a profile with which everything can still be read if some of the disks fail.
type raid struct {
	profile string
	disks   int
	faulty  int // number of disks that can fail at the same time
}

// redundant contains all of these profiles. For dup there's only one disk, but one of the two
// copies can fail.
var redundant = []raid{
	{profile: "dup", disks: 1, faulty: 1},
	{profile: "raid1", disks: 2, faulty: 1},
	{profile: "raid10", disks: 4, faulty: 1},
	{profile: "raid5", disks: 3, faulty: 1},
	{profile: "raid6", disks: 4, faulty: 2},
}

// getID returns a short name for an array with this profile, e.g. b16dup or b165.
func (r raid) getID(test string) string {
	return test + strings.NewReplacer("raid", "", "+", "").Replace(r.profile)
}

// array is a filesystem on several disks. Each of them uses an NBD server that can make it fail.
type array struct {
	c       *harness.Ctx
	id      string
	profile string
	letter  string
	images  []string
	disks   []*nbdcache.Server
}

const (
	arrayDisk = 512 * mib // size of each disk's partition
	partOf    = mib       // offset of the filesystem on each disk
)

// newArray creates an array using NBD servers, attaches its disks and mounts it.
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

// createArray only creates the images of the disks.
func createArray(c *harness.Ctx, id, profile string, disks int) *array {
	return createArrayOf(c, id, profile, slices.Repeat([]int64{arrayDisk}, disks))
}

// createArrayOf does the same for disks with these sizes.
func createArrayOf(c *harness.Ctx, id, profile string, sizes []int64) *array {
	a := &array{c: c, id: id, profile: profile, letter: c.NextLetter()}

	var parts []string

	for i := range sizes {
		parts = append(parts, c.Path(fmt.Sprintf("%s_part%d.img", id, i)))

		defer os.Remove(parts[i])
	}

	c.Must(btrfsfs.MkfsArray(parts, sizes, strings.ToUpper(id), profile), "making the file system")

	for i, source := range parts {
		img := c.Path(fmt.Sprintf("%s_disk%d.img", id, i))
		part := image.Part{Source: source, Size: sizes[i], MBR: 0x83}
		_, err := image.CreateMBRDisk(img, []image.Part{part}, sizes[i]+2*mib, 512)

		c.Must(err, "making disk %d", i)

		a.images = append(a.images, img)
	}

	return a
}

func (a *array) getDiskID(i int) string {
	return fmt.Sprintf("%sd%d", a.id, i)
}

const remountScript = `
{{flush}}
fsutil volume dismount {{l}}: | Out-Null
if ($LASTEXITCODE) { throw "dismounting: $LASTEXITCODE" }
` + waitVolumeScript

// remount makes the driver read everything from the disks again. It dismounts the volume, which
// gets mounted again by the next access.
func (a *array) remount() {
	a.c.MustRunPS(renderPS(remountScript, a.letter), 5*time.Minute)
}

// remountFailed does the same as remount for a volume that has become read-only, and so can't be
// flushed.
func (a *array) remountFailed() {
	a.c.RunPS(renderPS(`fsutil volume dismount {{l}}:`, a.letter), 2*time.Minute)
	waitVolume(a.c, a.letter)
}

func (a *array) dismount() {
	a.c.MustRunPS(renderPS(`{{flush}}
fsutil volume dismount {{l}}: | Out-Null
mountvol {{l}}: /D`, a.letter), 5*time.Minute)
}

// removeDisk permanently unplugs one of the disks and deletes its image.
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

// copyMedium copies the filesystem as it is on the disk itself, without what Windows still has in
// memory. The caller has to delete the copy.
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

// findCopies returns where the first and the second copies are on the disk, for a filesystem on one
// disk with one or two copies of everything. It only includes chunks whose type (e.g. METADATA|DUP)
// begins with kind. Note that METADATA also contains DATA.
func (a *array) findCopies(kind string) [2][]nbdcache.Range {
	var sides [2][]nbdcache.Range

	for _, chunk := range a.readChunks() {
		if !strings.HasPrefix(chunk.Kind, kind) {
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

// failDisks makes all reads fail on as many disks as are allowed to at the same time, starting with
// disk i.
func (a *array) failDisks(i, faulty int) {
	for k := range faulty {
		a.disks[(i+k)%len(a.disks)].FailReads(listUnreadable()...)
	}
}

// listUnreadable returns the ranges that fail on an unreadable disk. This is everything except for
// the first MiB, which contains the superblock, and the copy of the superblock. For the latter it
// leaves only the 64 KiB that Btrfs keeps free there, as otherwise parts of files could still be
// read.
func listUnreadable() []nbdcache.Range {
	return []nbdcache.Range{
		{Start: partOf + mib, End: partOf + superblock2},
		{Start: partOf + superblock2 + 64<<10, End: partOf + arrayDisk},
	}
}

// repairDisks makes reads work again on all disks.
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

// createNoCOW creates a directory for files without copy on write and checksums.
func (a *array) createNoCOW(name string) {
	script := renderPS(`New-Item -ItemType Directory '{{l}}:\{{name}}' | Out-Null`, a.letter, "name", name)

	a.c.MustRunPS(script, time.Minute)
	runTool(a.c, "nocow", a.letter+`:\`+name)
}

func (a *array) checkFiles(want image.Tree, when string) {
	checkFiles(a.c, a.letter, want, a.profile+", "+when)
}
