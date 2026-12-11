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
	"volume-drivers.test/internal/common/report"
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
	off, _, err := image.MBRPartition(v.Image, 1, v.Spec.DiskSector)
	c.Must(err, "reading the partition table")
	return off
}

// read reads files in the guest: the hash of each, or "ERROR" if it can't be read.
func read(c *harness.Ctx, v *harness.Volume, names image.Tree) map[string]string {
	var list []string
	for n := range names {
		list = append(list, "'"+strings.ReplaceAll(n, "/", `\`)+"'")
	}
	out := c.PS(fmt.Sprintf(`
$sha = [Security.Cryptography.SHA256]::Create()
foreach ($n in %s) {
    try { $h = ($sha.ComputeHash([IO.File]::ReadAllBytes("%s:\$n")) | ForEach-Object { $_.ToString('x2') }) -join '' } catch { $h = 'ERROR' }
    "FILE $($n.Replace('\', '/')) $h"
}`, strings.Join(list, ","), v.Letter), 10*time.Minute).Stdout
	res := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 3 && f[0] == "FILE" {
			res[f[1]] = f[2]
		}
	}
	c.Expect(len(res) == len(names), "B5: reading the files:\n%s", report.Tail(out, 2000))
	return res
}

// metadataPairs returns the offsets of the metadata blocks (of 16 KiB) of which the image
// holds two copies.
func metadataPairs(img []byte) (pairs [][2]int64) {
	fsid := img[0x10020:0x10030]
	first := map[string]int64{}
	for off := int64(1 << 20); off+16384 <= int64(len(img)); off += 4096 {
		b := img[off : off+16384]
		if !bytes.Equal(b[0x20:0x30], fsid) || binary.LittleEndian.Uint64(b[0x30:]) == 0 {
			continue
		}
		key := string(b[:0x68])
		if o, ok := first[key]; !ok {
			first[key] = off
		} else if bytes.Equal(img[o:o+16384], b) {
			pairs = append(pairs, [2]int64{o, off})
		}
	}
	return
}

func damage(c *harness.Ctx) {
	dumps := c.Bugchecks()
	rng := rand.New(rand.NewPCG(c.Seed, 7400))
	junk := func(n int) []byte { return pattern.Bytes(c.Seed, rng.Uint64()>>1, n) }
	files := image.Files{"victim.bin": pattern.Bytes(c.Seed, 7401, 3*mib)}
	for i := 0; i < 40; i++ {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%5, i)] = pattern.Bytes(c.Seed, uint64(7500+i), 1000+i*7919)
	}
	want := files.Tree()
	v := c.NewVolume(harness.VolumeSpec{ID: "b5", Size: 400 * mib, HostFiles: files})
	v.Unmount()
	v.Unplug()
	base := fsOffset(c, v)
	load := func() []byte {
		p := v.PlainImage()
		defer os.Remove(p)
		b, err := os.ReadFile(p)
		c.Must(err, "reading the file system")
		return b
	}
	good := c.Path("b5_good.img")
	defer os.Remove(good)
	c.Must(image.CopyRegion(v.Image, 0, good, 0, fileSize(c, v.Image), true), "keeping a copy")

	// 1. a block of a file's data, of which there is one copy only
	plain := load()
	at := bytes.Index(plain, files["victim.bin"][1<<20:1<<20+4096])
	c.Expect(at > 0 && at%4096 == 0, "B5: the file's block isn't in the image")
	c.Must(image.WriteAt(v.Image, base+int64(at), junk(4096)), "damaging the disk")
	v.Plug()
	v.Mount()
	got := read(c, v, want)
	c.Expect(got["victim.bin"] == "ERROR", "B5: a damaged file reads as %s", got["victim.bin"])
	delete(got, "victim.bin")
	for n, h := range got {
		c.Expect(h == want[n], "B5: %s reads as %s after another file was damaged", n, h)
	}
	errors, recovered := scrub(c, v)
	c.Expect(errors > 0 && recovered == 0, "B5: scrub found %d errors and repaired %d, of one that can't be", errors, recovered)
	files["victim.bin"] = []byte("written again")
	want = files.Tree()
	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s', 'written again'); Write-VolumeCache %s`, v.Path("victim.bin"), v.Letter), time.Minute)
	before := errors
	if errors, _ = scrub(c, v); errors != 0 {
		c.Logf("B5: scrub finds %d errors (%d before) in a file that was written again", errors, before)
		v.Remount()
		errors, _ = scrub(c, v)
	}
	c.Expect(errors == 0, "B5: scrub finds %d errors (%d before) in a file that was written again, after a remount", errors, before)
	v.Unmount()
	v.Unplug()
	v.HostVerify(want)

	// 2. one copy of each metadata block
	plain = load()
	pairs := metadataPairs(plain)
	c.Expect(len(pairs) >= 4, "B5: only %d metadata blocks have a copy", len(pairs))
	for _, p := range pairs {
		c.Must(image.WriteAt(v.Image, base+p[0], junk(16384)), "damaging the disk")
	}
	v.Plug()
	v.Mount()
	for n, h := range read(c, v, want) {
		c.Expect(h == want[n], "B5: with one copy of the metadata damaged, %s reads as %s", n, h)
	}
	errors, recovered = scrub(c, v)
	c.Logf("B5: one copy of %d metadata blocks damaged: scrub found %d errors, repaired %d", len(pairs), errors, recovered)
	c.Expect(errors == recovered, "B5: scrub repaired %d of %d errors in metadata that has a good copy", recovered, errors)
	errors, _ = scrub(c, v)
	c.Expect(errors == 0, "B5: a second scrub still finds %d errors", errors)
	v.Unmount()
	v.Unplug()
	v.HostVerify(want)

	// 3. random damage, wherever the file system has written something: whatever still reads is right
	// (the volume may not mount at all, which only WinLUKS' volumes show without failing)
	if c.Enc.Encrypted() {
		files["victim.bin"] = pattern.Bytes(c.Seed, 7401, 3*mib)
		want = files.Tree()
		var used []int64
		for off := int64(0); off < int64(len(plain)); off += 4096 {
			if off != 0x10000 && !image.AllZero(plain[off:off+4096]) {
				used = append(used, off)
			}
		}
		for round := 1; round <= 10; round++ {
			c.Must(image.CopyRegion(good, 0, v.Image, 0, fileSize(c, good), true), "restoring the disk")
			for i := 0; i < 5*round; i++ {
				c.Must(image.WriteAt(v.Image, base+used[rng.IntN(len(used))], junk(4096)), "damaging the disk")
			}
			v.Plug()
			v.Mount()
			ok, bad := 0, 0
			for n, h := range read(c, v, want) {
				if h == "ERROR" {
					bad++
					continue
				}
				ok++
				c.Expect(h == want[n], "B5 round %d: %s reads as %s", round, n, h)
			}
			c.PS(fmt.Sprintf(`try { [IO.File]::WriteAllText('%[1]s:\new.txt', 'new'); Remove-Item -Recurse -Force '%[1]s:\dir1'; Write-VolumeCache %[1]s } catch { }`, v.Letter), 5*time.Minute)
			c.Logf("B5 round %d: %d blocks damaged: %d files read, %d gave an error", round, 5*round, ok, bad)
			v.Unmount()
			v.Unplug()
			c.ExpectNoNewBugchecks(dumps)
		}
	}
	v.Done()
}
