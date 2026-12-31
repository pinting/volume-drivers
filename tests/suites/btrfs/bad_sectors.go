// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B29",
		Name:    "btrfs-bad-sectors",
		OnlyEnc: "none",
		Run:     testBadSectors,
		Title: "single sectors that can't be read, all over the disks of a file system with two copies of everything, RAID1, RAID10, " +
			"RAID5 and RAID6: files are read right and written, a scrub repairs it all, and after that any disk can fail",
	})
}

// cutSuperblocks removes the locations of the superblocks from these ranges.
func cutSuperblocks(ranges []nbdcache.Range) []nbdcache.Range {
	var rest []nbdcache.Range

	for _, r := range ranges {
		for _, superblock := range []int64{partOf + superblockAt, partOf + superblock2} {
			if r.Start <= superblock && superblock < r.End {
				rest = append(rest, nbdcache.Range{Start: r.Start, End: superblock})
				r.Start = superblock + 4096
			}
		}

		rest = append(rest, r)
	}

	return rest
}

// failSectors makes sectors unreadable until they're written again. This affects half of the 64 KiB
// rows, with some of them having bad sectors on as many disks as are allowed to fail. It returns
// the number of sectors.
func (a *array) failSectors(rng *rand.Rand, faulty int) int64 {
	const (
		row        = 64 << 10
		rowSectors = row / 4096
	)

	bad := make([][]nbdcache.Range, len(a.disks))
	sectors := int64(0)

	for _, chunk := range a.readChunks() {
		for off := int64(0); off < a.getStripeSize(chunk); off += row {
			if rng.IntN(2) == 0 {
				continue
			}

			for _, i := range rng.Perm(len(chunk.Stripes))[:faulty] {
				first := rng.Int64N(rowSectors)
				count := min(1+rng.Int64N(4), rowSectors-first)
				stripe := chunk.Stripes[i]
				start := partOf + stripe.Start + off + first*4096
				bad[stripe.Device-1] = append(bad[stripe.Device-1], nbdcache.Range{Start: start, End: start + count*4096})
				sectors += count
			}
		}
	}

	for i, d := range a.disks {
		d.FailReads(cutSuperblocks(bad[i])...)
	}

	return sectors
}

// getStripeSize returns the size of a chunk on each of its disks.
func (a *array) getStripeSize(chunk btrfsfs.Chunk) int64 {
	stripes := len(chunk.Stripes)

	switch a.profile {
	case "raid10":
		return chunk.Length / int64(stripes/2)
	case "raid5":
		return chunk.Length / int64(stripes-1)
	case "raid6":
		return chunk.Length / int64(stripes-2)
	default:
		return chunk.Length
	}
}

func testBadSectors(c *harness.Ctx) {
	rng := rand.New(rand.NewPCG(c.Seed, 7600))

	for _, r := range redundant {
		b := newSectorTest(c, "B29", r, rng)

		for _, what := range []string{"scrubbed", "read", "written to"} {
			b.checkRound(what)
		}

		b.finish()
	}
}

// sectorTest is B29 or B60 for one profile.
type sectorTest struct {
	*array
	test    string
	raid    raid
	rng     *rand.Rand
	want    image.Tree
	changes uint64
}

// newSectorTest creates an array with the first files.
func newSectorTest(c *harness.Ctx, test string, r raid, rng *rand.Rand) *sectorTest {
	b := &sectorTest{
		array: newArray(c, r.getID(strings.ToLower(test)), r.profile, r.disks),
		test:  test,
		raid:  r,
		rng:   rng,
		want:  image.Tree{},
	}

	b.createNoCOW("nocow")
	b.addFiles()
	b.remount()
	b.checkFiles(b.want, "nothing failing")

	return b
}

// addFiles adds files with and without checksums, two of which replace old ones.
func (b *sectorTest) addFiles() {
	seed, n := b.c.Seed, b.changes
	files := image.Files{
		"large.bin": pattern.Bytes(seed, 7610+n, 3*mib),
		"odd.bin":   pattern.Bytes(seed, 7620+n, mib+777),
	}

	for i := range 40 {
		files[fmt.Sprintf("dir%d/f%02d.bin", n, i)] = pattern.Bytes(seed, 7700+n*40+uint64(i), 100+i*3001)
	}

	b.changes++

	putFiles(b.c, b.letter, files, "cow", "nocow")
	maps.Copy(b.want, files.Hash().AddPrefix("cow"))
	maps.Copy(b.want, files.Hash().AddPrefix("nocow"))
}

// checkRound makes sectors go bad, uses the filesystem in one of several ways, scrubs it, and then
// makes whole disks fail.
func (b *sectorTest) checkRound(what string) {
	when := "bad sectors, " + what

	b.remount()

	sectors := b.failSectors(b.rng, b.raid.faulty)
	before := b.countFailedReads()

	if what == "read" { // before anything else repairs the sectors
		checkOverlapped(b.c, b.letter, "cow/large.bin", 0)
		checkOverlapped(b.c, b.letter, "nocow/large.bin", 0)
	}

	if what != "scrubbed" {
		b.checkFiles(b.want, when)
	}

	if what == "written to" {
		b.addFiles()
		b.remount()
		b.checkFiles(b.want, when+", mounted again")
	}

	errors, recovered := scrub(b.c, b.letter)
	failed := b.countFailedReads() - before

	b.c.Logf("%s %s, %s: %d bad sectors, %d reads failed; the scrub found %d errors and repaired %d",
		b.test, b.profile, when, sectors, failed, errors, recovered)

	b.c.Expect(failed > 0, "%s %s, %s: no read failed", b.test, b.profile, when)
	b.c.Expect(errors == recovered,
		"%s %s, %s: the scrub repaired %d of %d errors", b.test, b.profile, when, recovered, errors)

	b.c.Expect(what != "scrubbed" || errors > 0, "%s %s, %s: the scrub found no errors", b.test, b.profile, when)
	checkClean(b.c, b.letter, b.profile+", "+when+", after a scrub")

	if b.profile != "dup" {
		b.checkDisksFailing(when)
	}

	b.repairDisks()
	b.remount()
	b.checkFiles(b.want, when+", all disks working again")
}

// checkDisksFailing checks that any disk can fail after the scrub. The others still have bad
// sectors in places where nothing is stored.
func (b *sectorTest) checkDisksFailing(when string) {
	for i := range b.disks {
		b.failDisks(i, b.raid.faulty)
		b.remount()
		b.checkFiles(b.want, fmt.Sprintf("%s, disk %d gone after the scrub", when, i))

		for k := range b.raid.faulty {
			b.disks[(i+k)%len(b.disks)].FailReads()
		}
	}
}
