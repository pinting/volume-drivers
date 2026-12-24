// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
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
	numbers []int // Windows' disk numbers
}

const arrayDisk = 512 * mib // of each disk's partition

// newArray makes an array whose disks are behind servers, plugs them in and mounts it.
func newArray(c *harness.Ctx, id, profile string, disks int) *array {
	a := makeArray(c, id, profile, disks)
	for i, img := range a.images {
		a.disks = append(a.disks, c.CacheDisk(a.disk(i), img, 512))
	}
	a.plug()
	return a
}

// makeArray makes the images of its disks only.
func makeArray(c *harness.Ctx, id, profile string, disks int) *array {
	a := &array{c: c, id: id, profile: profile, letter: c.Letter()}
	var parts []string
	for i := range disks {
		parts = append(parts, c.Path(fmt.Sprintf("%s_part%d.img", id, i)))
		defer os.Remove(parts[i])
	}
	c.Must(btrfsfs.MkfsArray(parts, arrayDisk, strings.ToUpper(id), profile), "making the file system")
	for i, p := range parts {
		img := c.Path(fmt.Sprintf("%s_disk%d.img", id, i))
		_, err := image.MBRDisk(img, []image.Part{{Source: p, Size: arrayDisk, MBR: 0x83}}, arrayDisk+2*mib, 512)
		c.Must(err, "making disk %d", i)
		a.images = append(a.images, img)
	}
	return a
}

func (a *array) disk(i int) string { return fmt.Sprintf("%sd%d", a.id, i) }

func (a *array) plug() {
	a.numbers = nil
	for i, img := range a.images {
		a.numbers = append(a.numbers, a.c.Attach(a.disk(i), img, harness.DiskOpts{Cache: a.disks[i]}))
	}
	a.c.Must(btrfsfs.Btrfs{}.MountOwnVolume(a.c.G, a.numbers[0], 1, a.letter), "mounting %s", a.profile)
}

// forget has the driver read everything from the disks again: the volume is dismounted, and mounted by the next access.
func (a *array) forget() {
	a.c.MustPS(fmt.Sprintf(`Write-VolumeCache %[1]s -ErrorAction Stop; fsutil volume dismount %[1]s: | Out-Null; if ($LASTEXITCODE) { throw "dismounting: $LASTEXITCODE" }
for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }`, a.letter), 5*time.Minute)
}

func (a *array) dismount() {
	a.c.MustPS(fmt.Sprintf(`Write-VolumeCache %[1]s -ErrorAction Stop; fsutil volume dismount %[1]s: | Out-Null; mountvol %[1]s: /D`, a.letter), 5*time.Minute)
}

func (a *array) done() {
	a.dismount()
	for i, img := range a.images {
		a.c.Detach(a.disk(i))
		a.disks[i].Stop()
		_ = os.Remove(img)
	}
}

// partOf is where the file system starts on each disk; its first MiB, with the superblock, stays readable, as does
// the superblock's copy at 64 MiB.
const partOf = mib

func everything() []nbdcache.Range {
	return []nbdcache.Range{{Start: partOf + mib, End: partOf + 64*mib}, {Start: partOf + 65*mib, End: partOf + arrayDisk}}
}

// copies returns, for a file system on one disk with one or two copies of everything, where on the disk the first
// ones and the second ones are: those of the chunks whose type (METADATA|DUP, say) contains kind.
func copies(c *harness.Ctx, img, kind string) (sides [2][]nbdcache.Range) {
	fs := c.Path("copies.img")
	defer os.Remove(fs)
	c.Must(image.CopyRegion(img, partOf, fs, 0, arrayDisk, true), "copying the file system")
	r, err := hostexec.Run(nil, 0, "btrfs", "inspect-internal", "dump-tree", "-t", "chunk", fs)
	c.Must(err, "reading the chunk tree")
	var length int64
	chosen := false
	for _, l := range strings.Split(r.Output(), "\n") {
		var stripe, dev int
		var off int64
		if _, err := fmt.Sscanf(strings.TrimSpace(l), "length %d", &length); err == nil {
			chosen = strings.Contains(l[strings.LastIndexByte(l, ' '):], kind)
			continue
		}
		if _, err := fmt.Sscanf(strings.TrimSpace(l), "stripe %d devid %d offset %d", &stripe, &dev, &off); err == nil && stripe < 2 && chosen {
			sides[stripe] = append(sides[stripe], nbdcache.Range{Start: partOf + off, End: partOf + off + length})
		}
	}
	c.Expect(len(sides[0]) > 0 && (len(sides[1]) == 0 || len(sides[1]) == len(sides[0])), "the chunk tree:\n%s", report.Tail(r.Output(), 3000))
	return
}

func unreadableDisk(c *harness.Ctx) {
	dumps := c.Bugchecks()
	files := image.Files{"large.bin": pattern.Bytes(c.Seed, 7801, 3*mib), "odd.bin": pattern.Bytes(c.Seed, 7802, mib+777)}
	for i := range 60 {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(7810+i), 100+i*3001)
	}
	src := c.Path("b16_files")
	c.Must(files.Write(src), "writing the files")
	const guestSrc = `C:\wltree16`
	c.Must(c.G.PushTree(src, guestSrc), "pushing the files")
	defer c.PS("Remove-Item -Recurse -Force "+guestSrc, time.Minute)

	for _, p := range []struct {
		profile       string
		disks, faulty int // of so many disks, so many may fail at once
	}{{"dup", 1, 1}, {"raid1", 2, 1}, {"raid10", 4, 1}, {"raid5", 3, 1}, {"raid6", 4, 2}} {
		a := newArray(c, "b16"+strings.TrimPrefix(p.profile, "raid"), p.profile, p.disks)
		btrtest(c, "nocow", a.root("nocow", true))
		c.MustPS(fmt.Sprintf(`foreach ($d in 'cow', 'nocow') { robocopy %s %s:\$d /E /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null; if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE" } }; exit 0`,
			guestSrc, a.letter), 5*time.Minute)
		want := image.Tree{}
		for n, h := range files.Tree() {
			want["cow/"+n], want["nocow/"+n] = h, h
		}
		a.forget()
		a.expect(want, "nothing failing")

		var faults []func()
		if p.profile == "dup" {
			sides := copies(c, a.images[0], "")
			for _, side := range sides {
				faults = append(faults, func() { a.disks[0].FailReads(side...) })
			}
		} else {
			for i := range p.disks {
				faults = append(faults, func() {
					for k := range p.faulty {
						a.disks[(i+k)%p.disks].FailReads(everything()...)
					}
				})
			}
		}
		for i, fail := range faults {
			// Each round reads what the one before has repaired, too: the disk that failed then has to do for this one's.
			before := a.failed()
			when := fmt.Sprintf("part %d of %d unreadable", i+1, len(faults))
			c.Logf("B16 %s: %s", p.profile, when)
			fail()
			a.forget()
			a.expect(want, when)
			name := fmt.Sprintf("cow/written%d.bin", i)
			data := pattern.Bytes(c.Seed, uint64(7900+i), 300000+i)
			local := c.Path("written.bin")
			c.Must(os.WriteFile(local, data, 0o644), "writing")
			c.Must(c.G.Push(a.letter+`:\cow`, local), "pushing a file")
			c.MustPS(fmt.Sprintf(`Rename-Item %s:\cow\written.bin written%d.bin; Write-VolumeCache %[1]s`, a.letter, i), time.Minute)
			want[name] = image.BytesSHA256(data)
			c.Logf("B16 %s, %s: %d reads failed", p.profile, when, a.failed()-before)
			c.Expect(a.failed() > before, "B16 %s, %s: no read failed", p.profile, when)
			a.works()
		}
		a.forget()
		a.expect(want, "all disks working again")
		out := btrtest(c, "scrub", a.letter)
		c.Expect(strings.Contains(out, "SCRUB errors=0 "), "B16 %s: scrub after the repairs: %s", p.profile, out)
		a.forget()
		a.expect(want, "after a scrub")

		// no disk can be read: errors, but no wrong contents, and all is there again afterwards
		for _, d := range a.disks {
			d.FailReads(everything()...)
		}
		var wrong []string
		for n, h := range a.read(want) {
			if h != "ERROR" && h != want[n] {
				wrong = append(wrong, n+": "+h)
			}
		}
		slices.Sort(wrong)
		c.Expect(len(wrong) == 0, "B16 %s: %d files have other contents while no disk can be read: %s", p.profile, len(wrong), report.Head(strings.Join(wrong, "; "), 1200))
		a.works()
		a.forget()
		a.expect(want, "after no disk could be read")
		a.done()
	}
	c.ExpectNoNewBugchecks(dumps)
}

// root returns the path of a folder of the volume, which is made if asked for.
func (a *array) root(name string, create bool) string {
	if create {
		a.c.MustPS(fmt.Sprintf(`New-Item -ItemType Directory %s:\%s | Out-Null`, a.letter, name), time.Minute)
	}
	return a.letter + `:\` + name
}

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

func (a *array) read(names image.Tree) map[string]string {
	return read(a.c, &harness.Volume{Letter: a.letter}, names)
}

func (a *array) expect(want image.Tree, when string) {
	var bad []string
	for n, h := range a.read(want) {
		if h != want[n] {
			bad = append(bad, n+": "+h)
		}
	}
	slices.Sort(bad)
	if len(bad) > 0 {
		name, _, _ := strings.Cut(bad[0], ": ")
		a.c.Logf("%s %s, %s: %s", a.c.Test.ID, a.profile, when, strings.TrimSpace(a.c.PS(fmt.Sprintf(
			`Get-ChildItem %[1]s:\ -ErrorVariable e -ErrorAction SilentlyContinue | ForEach-Object Name; "$e"; try { [void][IO.File]::ReadAllBytes('%[1]s:\%[2]s') } catch { "$_" }`,
			a.letter, strings.ReplaceAll(name, "/", `\`)), time.Minute).Stdout))
	}
	a.c.Expect(len(bad) == 0, "%s %s, %s: %d of %d files read wrong: %s", a.c.Test.ID, a.profile, when, len(bad), len(want), report.Head(strings.Join(bad, "; "), 1200))
}
