// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B16",
		Name:    "btrfs-unreadable-disk",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     unreadableDisk,
		Title: "disks that can't be read any more (I/O errors), one after the other, in a file system with two copies of everything, " +
			"RAID1, RAID10, RAID5 and RAID6: all is read from the others and repaired; what no disk has is an error, never wrong contents",
	})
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
	a := makeArray(c, id, profile, disks)
	first := 0

	for i, img := range a.images {
		a.disks = append(a.disks, c.CacheDisk(a.disk(i), img, 512))

		if n := c.Attach(a.disk(i), img, harness.DiskOpts{Cache: a.disks[i]}); i == 0 {
			first = n
		}
	}

	c.Must(btrfsfs.Btrfs{}.MountOwnVolume(c.Guest, first, 1, a.letter), "mounting %s", a.profile)

	return a
}

// makeArray makes the images of its disks only.
func makeArray(c *harness.Ctx, id, profile string, disks int) *array {
	a := &array{c: c, id: id, profile: profile, letter: c.NextLetter()}
	var parts []string

	for i := range disks {
		parts = append(parts, c.Path(fmt.Sprintf("%s_part%d.img", id, i)))

		defer os.Remove(parts[i])
	}

	c.Must(btrfsfs.MkfsArray(parts, arrayDisk, strings.ToUpper(id), profile), "making the file system")

	for i, p := range parts {
		img := c.Path(fmt.Sprintf("%s_disk%d.img", id, i))
		_, err := image.CreateMBRDisk(img, []image.Part{{Source: p, Size: arrayDisk, MBR: 0x83}}, arrayDisk+2*mib, 512)

		c.Must(err, "making disk %d", i)

		a.images = append(a.images, img)
	}

	return a
}

func (a *array) disk(i int) string {
	return fmt.Sprintf("%sd%d", a.id, i)
}

// forget has the driver read everything from the disks again: the volume is dismounted, and mounted by the next access.
func (a *array) forget() {
	a.c.MustRunPS(fmt.Sprintf(`Write-VolumeCache %[1]s -ErrorAction Stop; fsutil volume dismount %[1]s: | Out-Null; if ($LASTEXITCODE) { throw "dismounting: $LASTEXITCODE" }`+
		awaitVolumePS, a.letter), 5*time.Minute)
}

// forgetFailed is forget for a volume that has turned read-only, which can't be flushed.
func (a *array) forgetFailed() {
	a.c.RunPS(fmt.Sprintf(`fsutil volume dismount %s:`, a.letter), 2*time.Minute)
	awaitVolume(a.c, a.letter)
}

func (a *array) dismount() {
	a.c.MustRunPS(fmt.Sprintf(`Write-VolumeCache %[1]s -ErrorAction Stop; fsutil volume dismount %[1]s: | Out-Null; mountvol %[1]s: /D`, a.letter), 5*time.Minute)
}

// remove unplugs one of the disks for good and deletes its image.
func (a *array) remove(i int) {
	a.c.Detach(a.disk(i))

	if a.disks != nil {
		a.disks[i].Stop()
	}

	a.c.Must(os.Remove(a.images[i]), "removing an image")
}

func (a *array) done() {
	a.dismount()

	for i := range a.images {
		a.remove(i)
	}
}

// medium copies the file system that a disk itself holds, whatever Windows has in its memory. The caller deletes it.
func (a *array) medium(i int) string {
	disk, fs := a.c.Path(a.id+"_medium.img"), a.c.Path(fmt.Sprintf("%s_fs%d.img", a.id, i))

	defer os.Remove(disk)

	a.c.Must(a.disks[i].CopyMedium(disk), "copying disk %d", i)
	a.c.Must(image.CopyRegion(disk, partOf, fs, 0, arrayDisk, true), "copying the file system")

	return fs
}

// chunks reads the chunk tree from the disks.
func (a *array) chunks() []btrfsfs.Chunk {
	var devices []string

	for i := range a.disks {
		devices = append(devices, a.medium(i))

		defer os.Remove(devices[i])
	}

	return chunkTree(a.c, devices...)
}

// copies returns, for a file system on one disk with one or two copies of everything, where on the disk the first
// ones and the second ones are: those of the chunks whose type (METADATA|DUP, say) contains kind.
func (a *array) copies(kind string) (sides [2][]nbdcache.Range) {
	for _, k := range a.chunks() {
		if !strings.Contains(k.Kind, kind) {
			continue
		}

		for i, s := range k.Stripes {
			sides[i] = append(sides[i], nbdcache.Range{Start: partOf + s.Start, End: partOf + s.Start + k.Length})
		}
	}

	a.c.Expect(len(sides[0]) > 0 && (len(sides[1]) == 0 || len(sides[1]) == len(sides[0])), "chunks with one and two copies: %v", sides)

	return
}

// failFrom has as many disks as may fail at once refuse all reads, the first of them disk i.
func (a *array) failFrom(i, faulty int) {
	for k := range faulty {
		a.disks[(i+k)%len(a.disks)].FailReads(everything()...)
	}
}

// everything is what an unreadable disk can't read: all but its first MiB, with the superblock, and that one's copy.
func everything() []nbdcache.Range {
	return []nbdcache.Range{{Start: partOf + mib, End: partOf + superblock2}, {Start: partOf + superblock2 + mib, End: partOf + arrayDisk}}
}

// works has all disks read again.
func (a *array) works() {
	for _, d := range a.disks {
		d.FailReads()
	}
}

func (a *array) failed() (n int) {
	for _, d := range a.disks {
		n += d.Stats().FailedReads
	}

	return
}

// makeNoCOW makes a folder for files without copy on write and without checksums.
func (a *array) makeNoCOW(name string) {
	a.c.MustRunPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\%s | Out-Null`, a.letter, name), time.Minute)
	btrtest(a.c, "nocow", a.letter+`:\`+name)
}

func (a *array) expect(want image.Tree, when string) {
	expectFiles(a.c, a.letter, want, a.profile+", "+when)
}

// ---- disks that can't be read ----

func unreadableDisk(c *harness.Ctx) {
	files := image.Files{"large.bin": pattern.Bytes(c.Seed, 7801, 3*mib), "odd.bin": pattern.Bytes(c.Seed, 7802, mib+777)}

	for i := range 60 {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(7810+i), 100+i*3001)
	}

	for _, r := range redundant {
		a := newArray(c, r.id("b16"), r.profile, r.disks)

		a.makeNoCOW("nocow")
		putFiles(c, a.letter, files, "cow", "nocow")

		want := image.MergeTrees(files.Hash().AddPrefix("cow"), files.Hash().AddPrefix("nocow"))

		a.forget()
		a.expect(want, "nothing failing")

		oneAfterTheOther(a, r, want)
		a.forget()
		a.expect(want, "all disks working again")
		expectClean(c, a.letter, r.profile+", after the repairs")
		a.forget()
		a.expect(want, "after a scrub")

		// no disk can be read: errors, but no wrong contents, and all is there again afterwards
		a.failFrom(0, len(a.disks))

		wrong := differences(want, hashes(c, a.letter, want), true)

		c.Expect(len(wrong) == 0, "B16 %s: %d files have other contents while no disk can be read: %s", r.profile, len(wrong), report.Head(strings.Join(wrong, "; "), 1200))
		a.works()
		a.forget()
		a.expect(want, "after no disk could be read")
		a.done()
	}
}

// oneAfterTheOther makes each disk (or each copy, with dup) unreadable in turn, and adds a file to want each time.
func oneAfterTheOther(a *array, r raid, want image.Tree) {
	var faults []func()

	if r.profile == "dup" {
		for _, side := range a.copies("") {
			faults = append(faults, func() { a.disks[0].FailReads(side...) })
		}
	} else {
		for i := range r.disks {
			faults = append(faults, func() { a.failFrom(i, r.faulty) })
		}
	}

	c := a.c

	for i, fail := range faults {
		// Each round reads what the one before has repaired, too: the disk that failed then has to do for this one's.
		before := a.failed()
		when := fmt.Sprintf("part %d of %d unreadable", i+1, len(faults))

		c.Logf("B16 %s: %s", r.profile, when)
		fail()
		a.forget()
		a.expect(want, when)

		written := image.Files{fmt.Sprintf("written%d.bin", i): pattern.Bytes(c.Seed, uint64(7900+i), 300000+i)}

		putFiles(c, a.letter, written, "cow")
		maps.Copy(want, written.Hash().AddPrefix("cow"))
		c.Logf("B16 %s, %s: %d reads failed", r.profile, when, a.failed()-before)
		c.Expect(a.failed() > before, "B16 %s, %s: no read failed", r.profile, when)
		a.works()
	}
}
