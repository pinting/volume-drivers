// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "B5",
		Name:  "btrfs-damage",
		Run:   testDamage,
		Title: "a damaged disk: bad data is an error, never wrong contents; bad metadata is read from its second copy and repaired; random damage crashes nothing",
	})
}

func getFileSize(c *harness.Ctx, path string) int64 {
	info, err := os.Stat(path)

	c.Must(err, "%s", path)

	return info.Size()
}

// findFSOffset is where in the disk image the file system starts.
func findFSOffset(c *harness.Ctx, v *harness.Volume) int64 {
	if v.Container != nil {
		return v.Container.DataOffset
	}

	off, _, err := image.FindMBRPartition(v.Image, 1, v.Spec.DiskSector)

	c.Must(err, "reading the partition table")

	return off
}

// goodDisk is an ejected volume and a copy of it, to start from again after damage.
type goodDisk struct {
	c      *harness.Ctx
	v      *harness.Volume
	copy   string
	offset int64 // where in the image the file system starts
}

// keepGood copies the volume's disk. The copy is deleted at the end of the test.
func keepGood(c *harness.Ctx, v *harness.Volume) *goodDisk {
	g := &goodDisk{c: c, v: v, copy: c.Path(v.Spec.ID + "_good.img"), offset: findFSOffset(c, v)}

	c.Defer(func() { os.Remove(g.copy) })
	c.Must(image.CopyRegion(v.Image, 0, g.copy, 0, getFileSize(c, v.Image), true), "keeping a copy")

	return g
}

func (g *goodDisk) restore() {
	g.c.Must(image.CopyRegion(g.copy, 0, g.v.Image, 0, getFileSize(g.c, g.copy), true), "restoring the disk")
}

// readFS reads the whole file system, as it is without encryption.
func (g *goodDisk) readFS() []byte {
	p := g.v.ExtractImage()

	defer os.Remove(p)

	b, err := os.ReadFile(p)

	g.c.Must(err, "reading the file system")

	return b
}

// writeJunk writes 4 KiB blocks of random bytes to the disk itself, at a place in the file system.
func (g *goodDisk) writeJunk(rng *rand.Rand, at int64, blocks int) {
	g.c.Must(image.WriteAt(g.v.Image, g.offset+at, pattern.Bytes(g.c.Seed, rng.Uint64()>>1, blocks*4096)),
		"damaging the disk")
}

// findMetadataPairs returns the offsets of the metadata blocks of which the image holds two copies.
func findMetadataPairs(img []byte) [][2]int64 {
	var pairs [][2]int64

	fsid := img[superblockAt+0x20:][:16]
	first := map[string]int64{}

	for off := int64(1 << 20); off+nodeSize <= int64(len(img)); off += 4096 {
		block := img[off : off+nodeSize]

		if !bytes.Equal(block[0x20:0x30], fsid) || binary.LittleEndian.Uint64(block[0x30:]) == 0 {
			continue
		}

		header := string(block[:0x68])
		other, known := first[header]

		if !known {
			first[header] = off
		} else if bytes.Equal(img[other:other+nodeSize], block) {
			pairs = append(pairs, [2]int64{other, off})
		}
	}

	return pairs
}

func testDamage(c *harness.Ctx) {
	rng := rand.New(rand.NewPCG(c.Seed, 7400))
	files := image.Files{"victim.bin": pattern.Bytes(c.Seed, 7401, 3*mib)}

	for i := range 40 {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%5, i)] = pattern.Bytes(c.Seed, uint64(7500+i), 1000+i*7919)
	}

	v := c.NewVolume(harness.VolumeSpec{ID: "b5", Size: 400 * mib, HostFiles: files})

	v.Eject()

	disk := keepGood(c, v)

	checkDamagedData(disk, rng, files)
	checkDamagedMetadata(disk, rng, files.Hash())

	// (the volume may not mount at all, which only WinLUKS' volumes show without failing)
	if c.Enc.IsEncrypted() {
		files["victim.bin"] = pattern.Bytes(c.Seed, 7401, 3*mib)

		checkDamagedAnywhere(disk, rng, files.Hash())
	}

	v.Done()
}

// checkDamagedData damages a block of a file's data, of which there is one copy only. In the end the file is written
// again.
func checkDamagedData(disk *goodDisk, rng *rand.Rand, files image.Files) {
	c, v := disk.c, disk.v
	at := bytes.Index(disk.readFS(), files["victim.bin"][1<<20:1<<20+4096])

	c.Expect(at > 0 && at%4096 == 0, "B5: the file's block isn't in the image")
	disk.writeJunk(rng, int64(at), 1)
	v.Insert()

	want := files.Hash()
	got := readHashes(c, v.Letter, want)

	c.Expect(got["victim.bin"] == "ERROR", "B5: a damaged file reads as %s", got["victim.bin"])
	delete(want, "victim.bin")

	bad := findDifferences(want, got, false)

	c.Expect(len(bad) == 0, "B5: other files read wrong after one was damaged: %s", strings.Join(bad, "; "))

	errors, recovered := scrub(c, v.Letter)

	c.Expect(errors > 0 && recovered == 0,
		"B5: scrub found %d errors and repaired %d, of one that can't be", errors, recovered)

	files["victim.bin"] = []byte("written again")

	rewriteDamaged(c, v)
	v.Eject()
	v.HostVerify(files.Hash())
}

// rewriteDamaged writes the damaged file again, after which a scrub finds nothing.
func rewriteDamaged(c *harness.Ctx, v *harness.Volume) {
	c.MustRunPS(renderPS(`[IO.File]::WriteAllText('{{l}}:\victim.bin', 'written again')
Write-VolumeCache {{l}}`, v.Letter), time.Minute)

	errors, _ := scrub(c, v.Letter)

	if errors != 0 {
		c.Logf("B5: scrub finds %d errors in a file that was written again", errors)
		v.Remount()
		checkClean(c, v.Letter, "a file was written again and the volume remounted")
	}
}

// checkDamagedMetadata damages one copy of each metadata block: the other one is read, and a scrub repairs the first.
func checkDamagedMetadata(disk *goodDisk, rng *rand.Rand, want image.Tree) {
	c, v := disk.c, disk.v
	pairs := findMetadataPairs(disk.readFS())

	c.Expect(len(pairs) >= 4, "B5: only %d metadata blocks have a copy", len(pairs))

	for _, p := range pairs {
		disk.writeJunk(rng, p[0], nodeSize/4096)
	}

	v.Insert()
	checkFiles(c, v.Letter, want, "with one copy of the metadata damaged")

	errors, recovered := scrub(c, v.Letter)

	c.Logf("B5: one copy of %d metadata blocks damaged: scrub found %d errors, repaired %d", len(pairs), errors,
		recovered)

	c.Expect(errors > 0 && errors == recovered,
		"B5: scrub repaired %d of %d errors in metadata that has a good copy", recovered, errors)

	checkClean(c, v.Letter, "after the metadata was repaired")
	v.Eject()
	v.HostVerify(want)
}

const useDamagedScript = `
try {
    [IO.File]::WriteAllText('{{l}}:\new.txt', 'new')
    Remove-Item -Recurse -Force '{{l}}:\dir1'
    Write-VolumeCache {{l}}
} catch { }`

// checkDamagedAnywhere damages blocks at random, wherever the file system has written something: whatever still reads
// is right.
func checkDamagedAnywhere(disk *goodDisk, rng *rand.Rand, want image.Tree) {
	c, v := disk.c, disk.v

	disk.restore()

	used := listUsedBlocks(disk.readFS())

	for round := 1; round <= 10; round++ {
		disk.restore()

		for range 5 * round {
			disk.writeJunk(rng, used[rng.IntN(len(used))], 1)
		}

		v.Insert()

		got := readHashes(c, v.Letter, want)
		wrong := findDifferences(want, got, true)
		failed := findDifferences(want, got, false)

		c.Expect(len(wrong) == 0, "B5 round %d: wrong contents: %s", round, strings.Join(wrong, "; "))
		c.Logf("B5 round %d: %d blocks damaged: %d of %d files gave an error", round, 5*round, len(failed), len(want))
		c.RunPS(renderPS(useDamagedScript, v.Letter), 5*time.Minute)
		v.Eject()
	}
}

// listUsedBlocks returns the offsets of the blocks of 4 KiB that aren't empty, without the superblock.
func listUsedBlocks(fs []byte) []int64 {
	var used []int64

	for off := int64(0); off < int64(len(fs)); off += 4096 {
		if off != superblockAt && !image.IsZero(fs[off:off+4096]) {
			used = append(used, off)
		}
	}

	return used
}
