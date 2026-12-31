// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B61",
		Name:    "btrfs-outdated-space",
		OnlyEnc: "none",
		Run:     testOutdatedSpace,
		Title: "a disk whose free space tree or old space cache says that some of what's in use is free: the next writes " +
			"mustn't overwrite any files, and afterwards Linux finds the free space right",
	})
}

const (
	freeSpaceTree   = 10
	freeSpaceInfo   = 198
	freeSpaceExtent = 199
)

func testOutdatedSpace(c *harness.Ctx) {
	checkOutdatedTree(c)
	checkDamagedCache(c)
}

// makeFragmented writes files to the folder old and deletes every third one, so that there's free space between
// them. It returns the files that are left.
func makeFragmented(c *harness.Ctx, v *harness.Volume) image.Files {
	files := image.Files{}

	for i := range 60 {
		files[fmt.Sprintf("f%02d.bin", i)] = pattern.Bytes(c.Seed, uint64(6100+i), 700<<10+i*9000)
	}

	putFiles(c, v.Letter, files, "old")
	v.Remount()

	var gone []string

	for i := 0; i < 60; i += 3 {
		name := fmt.Sprintf("f%02d.bin", i)
		gone = append(gone, v.Path(`old\`+name))

		delete(files, name)
	}

	c.MustRunPS("Remove-Item -ErrorAction Stop "+quoteList(gone), time.Minute)

	return files
}

// writeMore writes enough files to use the free space between the others.
func writeMore(c *harness.Ctx, v *harness.Volume, files image.Files) image.Tree {
	more := image.Files{}

	for i := range 50 {
		more[fmt.Sprintf("f%02d.bin", i)] = pattern.Bytes(c.Seed, uint64(6200+i), 300<<10+i*50000)
	}

	putFiles(c, v.Letter, more, "new")

	return image.MergeTrees(files.Hash().AddPrefix("old"), more.Hash().AddPrefix("new"))
}

// checkOutdatedTree makes each range in the free space tree start earlier than it should. If a chunk begins with free
// space, the range after it can end up at the same address, so that there are two of them.
func checkOutdatedTree(c *harness.Ctx) {
	c.FS = btrfsfs.New()

	v := c.NewVolume(harness.VolumeSpec{ID: "b61", Size: 400 * mib})
	files := makeFragmented(c, v)

	v.Eject()

	d := &craftedDisk{goodDisk: keepGood(c, v), rng: rand.New(rand.NewPCG(c.Seed, 6100))}
	d.plain = d.readFS()
	d.blocks = findTreeBlocks(d.plain)

	var from uint64 // end of the previous range that has been changed, or start of the chunk

	grown := 0

	d.editItems(freeSpaceTree, func(key, _ []byte) bool {
		start, length := getKeyID(key), getKeyOffset(key)

		if key[8] == freeSpaceInfo {
			from = start
		}

		if key[8] != freeSpaceExtent || from == 0 || start <= from {
			return false
		}

		extra := min(start-from, 512<<10)
		from = start + length

		binary.LittleEndian.PutUint64(key, start-extra)
		binary.LittleEndian.PutUint64(key[9:], length+extra)

		grown++

		return true
	})

	c.Logf("B61: %d ranges in the free space tree are too long", grown)
	v.Insert()

	want := writeMore(c, v, files)

	checkClean(c, v.Letter, "with an outdated free space tree")
	verifyVolume(c, v, want, "B61, free space tree")
}

// checkDamagedCache damages the old free space cache of each chunk.
func checkDamagedCache(c *harness.Ctx) {
	c.FS = btrfsfs.New("-O", "^free-space-tree,^block-group-tree")

	v := c.NewVolume(harness.VolumeSpec{ID: "b61c", Size: 2 << 30}) // see checkOldCacheNearlyFull
	files := makeFragmented(c, v)

	v.Eject()

	offset := findFSOffset(c, v)
	places := findCaches(c, v)

	c.Expect(len(places) > 0, "B61: the volume has no old cache")

	for i, place := range places {
		const generationAt = 256 // after the checksums of 64 sectors

		at := place + generationAt + int64(i%2)*32 // the generation, or an entry whose checksum is then wrong

		c.Must(image.WriteAt(v.Image, offset+at, pattern.Bytes(c.Seed, uint64(6300+i), 64)), "writing to the disk")
	}

	c.Logf("B61: %d caches damaged", len(places))
	v.Insert()

	want := writeMore(c, v, files)

	c.MustRunPS(renderPS(`Remove-Item -Recurse {{l}}:\old`, v.Letter), time.Minute)

	for name := range want {
		if strings.HasPrefix(name, "old") {
			delete(want, name)
		}
	}

	checkClean(c, v.Letter, "with a damaged cache")
	v.Eject()
	checkOldCache(c, v)
	v.Insert()
	verifyVolume(c, v, want, "B61, old cache")
}

// findCaches returns where the free space caches begin in the filesystem. They're the only files in the root tree.
func findCaches(c *harness.Ctx, v *harness.Volume) []int64 {
	img := v.ExtractImage()

	defer os.Remove(img)

	lines, err := btrfsfs.DumpTree("root", img)

	c.Must(err, "reading the root tree")

	chunks := readChunks(c, img)

	var places []int64

	for _, line := range lines {
		var address, size int64

		if _, err := fmt.Sscanf(strings.TrimSpace(line), "extent data disk byte %d nr %d", &address, &size); err == nil && address != 0 {
			places = append(places, findOnDisk(c, chunks, address)-partOf)
		}
	}

	return places
}
