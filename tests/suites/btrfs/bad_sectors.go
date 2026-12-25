// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"maps"
	"math/rand/v2"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B29",
		Name:    "btrfs-bad-sectors",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     badSectors,
		Title: "single sectors that can't be read, all over the disks of a file system with two copies of everything, RAID1, RAID10, " +
			"RAID5 and RAID6: files are read right and written, a scrub repairs it all, and after that any disk can fail",
	})
}

// besidesSuperblocks cuts the superblocks' places out of ranges of the disk.
func besidesSuperblocks(ranges []nbdcache.Range) (out []nbdcache.Range) {
	for _, r := range ranges {
		for _, sb := range []int64{partOf + superblockAt, partOf + superblock2} {
			if r.Start <= sb && sb < r.End {
				out = append(out, nbdcache.Range{Start: r.Start, End: sb})
				r.Start = sb + 4096
			}
		}

		out = append(out, r)
	}

	return
}

// spoil makes sectors unreadable until they are written to: in half of the rows of 64 KiB, some on as many of the disks as may fail.
func (a *array) spoil(rng *rand.Rand, faulty int) (sectors int64) {
	const row = 64 << 10
	bad := make([][]nbdcache.Range, len(a.disks))

	for _, k := range a.chunks() {
		// of the chunk's length, each stripe has its part
		data := map[string]int{"raid10": len(k.Stripes) / 2, "raid5": len(k.Stripes) - 1, "raid6": len(k.Stripes) - 2}[a.profile]
		size := k.Length / int64(max(data, 1))

		for off := int64(0); off < size; off += row {
			if rng.IntN(2) == 0 {
				continue
			}

			for _, i := range rng.Perm(len(k.Stripes))[:faulty] {
				first := rng.Int64N(16)
				n := min(1+rng.Int64N(4), 16-first)
				s := k.Stripes[i]
				at := partOf + s.Start + off + first*4096
				bad[s.Device-1] = append(bad[s.Device-1], nbdcache.Range{Start: at, End: at + n*4096})
				sectors += n
			}
		}
	}

	for i, d := range a.disks {
		d.FailReads(besidesSuperblocks(bad[i])...)
	}

	return
}

func badSectors(c *harness.Ctx) {
	rng := rand.New(rand.NewPCG(c.Seed, 7600))

	for _, r := range redundant {
		b := &sectorTest{array: newArray(c, r.id("b29"), r.profile, r.disks), raid: r, rng: rng, want: image.Tree{}}

		b.makeNoCOW("nocow")
		b.change()
		b.forget()
		b.expect(b.want, "nothing failing")

		for _, what := range []string{"scrubbed", "read", "written to"} {
			b.round(what)
		}

		b.done()
	}
}

// sectorTest is B29 with one profile.
type sectorTest struct {
	*array
	raid    raid
	rng     *rand.Rand
	want    image.Tree
	changes uint64
}

// change adds files, two of which take the place of old ones; with and without checksums.
func (b *sectorTest) change() {
	seed, n := b.c.Seed, b.changes
	files := image.Files{"large.bin": pattern.Bytes(seed, 7610+n, 3*mib), "odd.bin": pattern.Bytes(seed, 7620+n, mib+777)}

	for i := range 40 {
		files[fmt.Sprintf("dir%d/f%02d.bin", n, i)] = pattern.Bytes(seed, 7700+n*40+uint64(i), 100+i*3001)
	}

	b.changes++

	putFiles(b.c, b.letter, files, "cow", "nocow")
	maps.Copy(b.want, files.Hash().AddPrefix("cow"))
	maps.Copy(b.want, files.Hash().AddPrefix("nocow"))
}

// round has sectors go bad, uses the file system in one way or another, scrubs it and then has whole disks fail.
func (b *sectorTest) round(what string) {
	c, when := b.c, "bad sectors, "+what

	b.forget()

	sectors := b.spoil(b.rng, b.raid.faulty)
	before := b.failed()

	if what != "scrubbed" {
		b.expect(b.want, when)
	}

	if what == "written to" {
		b.change()
		b.forget()
		b.expect(b.want, when+", mounted again")
	}

	when = b.profile + ", " + when
	errors, recovered := scrub(c, b.letter)

	c.Logf("B29 %s: %d bad sectors, %d reads failed; the scrub found %d errors and repaired %d", when, sectors, b.failed()-before, errors, recovered)
	c.Expect(b.failed() > before, "B29 %s: no read failed", when)
	c.Expect(errors == recovered, "B29 %s: the scrub repaired %d of %d errors", when, recovered, errors)
	c.Expect(what != "scrubbed" || errors > 0, "B29 %s: the scrub found no errors", when)
	expectClean(c, b.letter, when+", after a scrub")

	// Now every disk can fail, though the others still have their bad sectors where nothing is stored.
	if b.profile != "dup" {
		for i := range b.disks {
			b.failFrom(i, b.raid.faulty)
			b.forget()
			b.expect(b.want, fmt.Sprintf("bad sectors, %s, disk %d gone after the scrub", what, i))

			for k := range b.raid.faulty {
				b.disks[(i+k)%len(b.disks)].FailReads()
			}
		}
	}

	b.works()
	b.forget()
	b.expect(b.want, "bad sectors, "+what+", all disks working again")
}
