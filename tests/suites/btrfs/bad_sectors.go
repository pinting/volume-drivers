// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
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

// stripe is a chunk's part on one disk.
type stripe struct {
	disk        int
	start, size int64 // on the disk
}

// chunks returns the stripes of each chunk, as Linux reads them.
func (a *array) chunks() (all [][]stripe) {
	args := []string{"btrfs", "inspect-internal", "dump-tree", "-t", "chunk"}
	for i, d := range a.disks {
		disk, fs := a.c.Path("chunks_disk.img"), a.c.Path(fmt.Sprintf("chunks_fs%d.img", i))
		a.c.Must(d.Medium(disk), "copying disk %d", i)
		a.c.Must(image.CopyRegion(disk, partOf, fs, 0, arrayDisk, true), "copying the file system")
		a.c.Must(os.Remove(disk), "removing a copy")
		defer os.Remove(fs)
		args = append(args, fs)
	}
	r, err := hostexec.Run(nil, 0, args...)
	a.c.Must(err, "reading the chunk tree")
	a.c.Expect(r.Code == 0, "reading the chunk tree: %s", report.Tail(r.Output(), 1000))
	var length int64
	for _, l := range strings.Split(r.Output(), "\n") {
		l = strings.TrimSpace(l)
		var n, dev int
		var off int64
		if _, err := fmt.Sscanf(l, "length %d", &length); err == nil {
			all = append(all, nil)
		} else if _, err := fmt.Sscanf(l, "stripe %d devid %d offset %d", &n, &dev, &off); err == nil && len(all) > 0 {
			all[len(all)-1] = append(all[len(all)-1], stripe{disk: dev - 1, start: partOf + off, size: length})
		}
	}
	a.c.Expect(len(all) >= 3, "the chunk tree:\n%s", report.Tail(r.Output(), 3000))
	for _, c := range all { // of the chunk's length, each stripe has its part
		data := map[string]int{"raid10": len(c) / 2, "raid5": len(c) - 1, "raid6": len(c) - 2}[a.profile]
		for i := range c {
			c[i].size /= int64(max(data, 1))
		}
	}
	return
}

// spoil makes sectors unreadable until they are written to: in half of the rows of 64 KiB, some on as many of the disks as may fail.
func (a *array) spoil(rng *rand.Rand, faulty int) (sectors int64) {
	const row = 64 << 10
	bad := make([][]nbdcache.Range, len(a.disks))
	for _, c := range a.chunks() {
		for off := int64(0); off < c[0].size; off += row {
			if rng.IntN(2) == 0 {
				continue
			}
			for _, i := range rng.Perm(len(c))[:faulty] {
				first := rng.Int64N(16)
				n := min(1+rng.Int64N(4), 16-first)
				at := c[i].start + off + first*4096
				bad[c[i].disk] = append(bad[c[i].disk], nbdcache.Range{Start: at, End: at + n*4096})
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
	dumps := c.Bugchecks()
	rng := rand.New(rand.NewPCG(c.Seed, 7600))
	const guestSrc = `C:\wltree29`
	defer c.PS("Remove-Item -Recurse -Force "+guestSrc+" -ErrorAction SilentlyContinue", time.Minute)

	for _, p := range []struct {
		profile       string
		disks, faulty int // of so many disks, so many may fail at once
	}{{"dup", 1, 1}, {"raid1", 2, 1}, {"raid10", 4, 1}, {"raid5", 3, 1}, {"raid6", 4, 2}} {
		a := newArray(c, "b29"+strings.TrimPrefix(p.profile, "raid"), p.profile, p.disks)
		want := image.Tree{}
		n := uint64(0)
		change := func() { // new files, two that take the place of old ones; with and without checksums
			files := image.Files{"large.bin": pattern.Bytes(c.Seed, 7610+n, 3*mib), "odd.bin": pattern.Bytes(c.Seed, 7620+n, mib+777)}
			for i := range 40 {
				files[fmt.Sprintf("dir%d/f%02d.bin", n, i)] = pattern.Bytes(c.Seed, 7700+n*40+uint64(i), 100+i*3001)
			}
			n++
			src := c.Path("b29_files")
			c.Must(files.Write(src), "writing the files")
			defer os.RemoveAll(src)
			c.Must(c.G.PushTree(src, guestSrc), "pushing the files")
			c.MustPS(fmt.Sprintf(`foreach ($d in 'cow', 'nocow') { robocopy %[1]s %[2]s:\$d /E /IS /IT /IM /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null; if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE" } }
Remove-Item -Recurse -Force %[1]s; Write-VolumeCache %[2]s -ErrorAction Stop; exit 0`, guestSrc, a.letter), 5*time.Minute)
			for name, h := range files.Tree() {
				want["cow/"+name], want["nocow/"+name] = h, h
			}
		}
		btrtest(c, "nocow", a.root("nocow", true))
		change()
		a.forget()
		a.expect(want, "nothing failing")

		for _, what := range []string{"scrubbed", "read", "written to"} {
			a.forget()
			sectors := a.spoil(rng, p.faulty)
			before := a.failed()
			when := "bad sectors, " + what
			if what != "scrubbed" {
				a.expect(want, when)
			}
			if what == "written to" {
				change()
				a.forget()
				a.expect(want, when+", mounted again")
			}
			errors, recovered := scrub(c, &harness.Volume{Letter: a.letter})
			c.Logf("B29 %s, %s: %d bad sectors, %d reads failed; the scrub found %d errors and repaired %d", p.profile, when, sectors, a.failed()-before, errors, recovered)
			c.Expect(a.failed() > before, "B29 %s, %s: no read failed", p.profile, when)
			c.Expect(errors == recovered, "B29 %s, %s: the scrub repaired %d of %d errors", p.profile, when, recovered, errors)
			c.Expect(what != "scrubbed" || errors > 0, "B29 %s: the scrub found no errors", p.profile)
			errors, _ = scrub(c, &harness.Volume{Letter: a.letter})
			c.Expect(errors == 0, "B29 %s, %s: a second scrub still finds %d errors", p.profile, when, errors)

			// Now every disk can fail, though the others still have their bad sectors where nothing is stored.
			if p.profile != "dup" {
				for i := range p.disks {
					for k := range p.faulty {
						a.disks[(i+k)%p.disks].FailReads(everything()...)
					}
					a.forget()
					a.expect(want, fmt.Sprintf("%s, disk %d gone after the scrub", when, i))
					for k := range p.faulty {
						a.disks[(i+k)%p.disks].FailReads()
					}
				}
			}
			a.works()
			a.forget()
			a.expect(want, when+", all disks working again")
		}
		a.done()
	}
	c.ExpectNoNewBugchecks(dumps)
}
