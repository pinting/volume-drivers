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
	harness.Register(harness.Test{
		ID:     "B5",
		Name:   "btrfs-damage",
		OnlyFS: "btrfs",
		Run:    damage,
		Title:  "a damaged disk: bad data is an error, never wrong contents; bad metadata is read from its second copy and repaired; random damage crashes nothing",
	})
}

func fileSize(c *harness.Ctx, path string) int64 {
	st, err := os.Stat(path)

	c.Must(err, "%s", path)

	return st.Size()
}

// fsOffset is where in the disk image the file system starts.
func fsOffset(c *harness.Ctx, v *harness.Volume) int64 {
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
	g := &goodDisk{c: c, v: v, copy: c.Path(v.Spec.ID + "_good.img"), offset: fsOffset(c, v)}

	c.Defer(func() { os.Remove(g.copy) })
	c.Must(image.CopyRegion(v.Image, 0, g.copy, 0, fileSize(c, v.Image), true), "keeping a copy")

	return g
}

func (g *goodDisk) restore() {
	g.c.Must(image.CopyRegion(g.copy, 0, g.v.Image, 0, fileSize(g.c, g.copy), true), "restoring the disk")
}

// load reads the whole file system, as it is without encryption.
func (g *goodDisk) load() []byte {
	p := g.v.ExtractImage()

	defer os.Remove(p)

	b, err := os.ReadFile(p)

	g.c.Must(err, "reading the file system")

	return b
}

// junk writes 4 KiB blocks of random bytes to the disk itself, at a place in the file system.
func (g *goodDisk) junk(rng *rand.Rand, at int64, blocks int) {
	g.c.Must(image.WriteAt(g.v.Image, g.offset+at, pattern.Bytes(g.c.Seed, rng.Uint64()>>1, blocks*4096)), "damaging the disk")
}

// metadataPairs returns the offsets of the metadata blocks of which the image holds two copies.
func metadataPairs(img []byte) (pairs [][2]int64) {
	fsid := img[superblockAt+32:][:16]
	first := map[string]int64{}

	for off := int64(1 << 20); off+nodeSize <= int64(len(img)); off += 4096 {
		b := img[off : off+nodeSize]

		if !bytes.Equal(b[0x20:0x30], fsid) || binary.LittleEndian.Uint64(b[0x30:]) == 0 {
			continue
		}

		key := string(b[:0x68])

		if o, ok := first[key]; !ok {
			first[key] = off
		} else if bytes.Equal(img[o:o+nodeSize], b) {
			pairs = append(pairs, [2]int64{o, off})
		}
	}

	return
}

func damage(c *harness.Ctx) {
	rng := rand.New(rand.NewPCG(c.Seed, 7400))
	files := image.Files{"victim.bin": pattern.Bytes(c.Seed, 7401, 3*mib)}

	for i := range 40 {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%5, i)] = pattern.Bytes(c.Seed, uint64(7500+i), 1000+i*7919)
	}

	v := c.NewVolume(harness.VolumeSpec{ID: "b5", Size: 400 * mib, HostFiles: files})

	v.Eject()

	disk := keepGood(c, v)

	damagedData(disk, rng, files)
	damagedMetadata(disk, rng, files.Hash())

	// (the volume may not mount at all, which only WinLUKS' volumes show without failing)
	if c.Enc.IsEncrypted() {
		files["victim.bin"] = pattern.Bytes(c.Seed, 7401, 3*mib)

		damagedAnywhere(disk, rng, files.Hash())
	}

	v.Done()
}

// damagedData damages a block of a file's data, of which there is one copy only. In the end the file is written again.
func damagedData(disk *goodDisk, rng *rand.Rand, files image.Files) {
	c, v := disk.c, disk.v
	at := bytes.Index(disk.load(), files["victim.bin"][1<<20:1<<20+4096])

	c.Expect(at > 0 && at%4096 == 0, "B5: the file's block isn't in the image")
	disk.junk(rng, int64(at), 1)
	v.Insert()

	want := files.Hash()
	got := hashes(c, v.Letter, want)

	c.Expect(got["victim.bin"] == "ERROR", "B5: a damaged file reads as %s", got["victim.bin"])
	delete(want, "victim.bin")

	bad := differences(want, got, false)

	c.Expect(len(bad) == 0, "B5: other files read wrong after one was damaged: %s", strings.Join(bad, "; "))

	errors, recovered := scrub(c, v.Letter)

	c.Expect(errors > 0 && recovered == 0, "B5: scrub found %d errors and repaired %d, of one that can't be", errors, recovered)

	files["victim.bin"] = []byte("written again")

	c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s', 'written again'); Write-VolumeCache %s`, v.Path("victim.bin"), v.Letter), time.Minute)

	if again, _ := scrub(c, v.Letter); again != 0 {
		c.Logf("B5: scrub finds %d errors (%d before) in a file that was written again", again, errors)
		v.Remount()
		expectClean(c, v.Letter, "a file was written again and the volume remounted")
	}

	v.Eject()
	v.HostVerify(files.Hash())
}

// damagedMetadata damages one copy of each metadata block: the other one is read, and a scrub repairs the first.
func damagedMetadata(disk *goodDisk, rng *rand.Rand, want image.Tree) {
	c, v := disk.c, disk.v
	pairs := metadataPairs(disk.load())

	c.Expect(len(pairs) >= 4, "B5: only %d metadata blocks have a copy", len(pairs))

	for _, p := range pairs {
		disk.junk(rng, p[0], nodeSize/4096)
	}

	v.Insert()
	expectFiles(c, v.Letter, want, "with one copy of the metadata damaged")

	errors, recovered := scrub(c, v.Letter)

	c.Logf("B5: one copy of %d metadata blocks damaged: scrub found %d errors, repaired %d", len(pairs), errors, recovered)
	c.Expect(errors > 0 && errors == recovered, "B5: scrub repaired %d of %d errors in metadata that has a good copy", recovered, errors)
	expectClean(c, v.Letter, "after the metadata was repaired")
	v.Eject()
	v.HostVerify(want)
}

// damagedAnywhere damages blocks at random, wherever the file system has written something: whatever still reads is right.
func damagedAnywhere(disk *goodDisk, rng *rand.Rand, want image.Tree) {
	c, v := disk.c, disk.v

	disk.restore()

	plain := disk.load()
	var used []int64

	for off := int64(0); off < int64(len(plain)); off += 4096 {
		if off != superblockAt && !image.IsZero(plain[off:off+4096]) {
			used = append(used, off)
		}
	}

	for round := 1; round <= 10; round++ {
		disk.restore()

		for range 5 * round {
			disk.junk(rng, used[rng.IntN(len(used))], 1)
		}

		v.Insert()

		got := hashes(c, v.Letter, want)
		wrong := differences(want, got, true)

		c.Expect(len(wrong) == 0, "B5 round %d: wrong contents: %s", round, strings.Join(wrong, "; "))
		c.Logf("B5 round %d: %d blocks damaged: %d of %d files gave an error", round, 5*round, len(differences(want, got, false)), len(want))
		c.RunPS(fmt.Sprintf(`try { [IO.File]::WriteAllText('%[1]s:\new.txt', 'new'); Remove-Item -Recurse -Force '%[1]s:\dir1'; Write-VolumeCache %[1]s } catch { }`, v.Letter), 5*time.Minute)
		v.Eject()
	}
}
