// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B20",
		Name:    "btrfs-degraded",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     degraded,
		Title: "RAID1, RAID10, RAID5 and RAID6 without one of their disks: not mounted unless it's allowed, then read and written; the disk " +
			"comes back out of date, before the mount or while the volume is in use: nothing old is read, and a scrub brings it up to date",
	})
}

// superblock returns the file system's ID, as WinBtrfs names its registry key, and the last commit that a disk knows of.
func superblock(c *harness.Ctx, img string) (fsid string, generation uint64) {
	f, err := os.Open(img)
	c.Must(err, "opening a disk")
	defer f.Close()
	sb := make([]byte, 0x50)
	_, err = f.ReadAt(sb, partOf+64<<10)
	c.Must(err, "reading a superblock")
	id := sb[0x20:0x30]
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), binary.LittleEndian.Uint64(sb[0x48:])
}

func degraded(c *harness.Ctx) {
	dumps := c.Bugchecks()
	for _, p := range []struct {
		profile string
		disks   int
	}{{"raid1", 2}, {"raid10", 4}, {"raid5", 3}, {"raid6", 4}} {
		withoutADisk(c, p.profile, p.disks)
	}
	c.ExpectNoNewBugchecks(dumps)
}

func withoutADisk(c *harness.Ctx, profile string, disks int) {
	a := makeArray(c, "b20"+strings.TrimPrefix(profile, "raid"), profile, disks)
	fsid, _ := superblock(c, a.images[0])
	key := `HKLM:\SYSTEM\CurrentControlSet\Services\btrfs\` + fsid
	c.Defer(func() {
		c.PS(fmt.Sprintf(`Remove-ItemProperty '%s' AllowDegraded -ErrorAction SilentlyContinue`, key), time.Minute)
	})

	numbers := make([]int, disks) // Windows' disk numbers, -1: not plugged in
	for i := range numbers {
		numbers[i] = -1
	}
	attach := func(disks ...int) {
		for _, i := range disks {
			numbers[i] = c.Attach(a.disk(i), a.images[i], harness.DiskOpts{})
		}
	}
	mount := func(by int) {
		c.Must(btrfsfs.Btrfs{}.MountOwnVolume(c.G, numbers[by], 1, a.letter), "%s %s: mounting", c.Test.ID, profile)
	}
	detach := func() { // all that are plugged in
		for i, n := range numbers {
			if n >= 0 {
				c.Detach(a.disk(i))
				numbers[i] = -1
			}
		}
	}
	missing := func(want int, when string) {
		out := btrtest(c, "devices", a.letter)
		c.Expect(strings.Count(out, "missing=1") == want, "%s %s, %s: not %d disk(s) missing:\n%s", c.Test.ID, profile, when, want, out)
	}

	want := image.Tree{}
	n := uint64(0)
	const gaps, small = 1000, 12 << 10
	guest := `C:\wltree20`
	change := func(name string) { // new files, one that takes the place of an old one, and one less
		dir := c.Path(name)
		files := image.Files{"replaced.bin": pattern.Bytes(c.Seed, 8300+n, 2*mib+int(n)*1001)}
		for i := range 20 {
			files[fmt.Sprintf("%s/f%02d.bin", name, i)] = pattern.Bytes(c.Seed, 8320+n*20+uint64(i), 50+i*17001)
		}
		// each time a part of the gaps between old files is filled (see below)
		for i := range gaps / 8 {
			files[fmt.Sprintf("%s/g%03d.bin", name, i)] = pattern.Bytes(c.Seed, 9000+n*gaps+uint64(i), small)
		}
		n++
		c.Must(files.Write(dir), "writing files")
		defer os.RemoveAll(dir)
		c.Must(c.G.PushTree(dir, guest), "pushing files")
		c.MustPS(fmt.Sprintf(`robocopy %[1]s %[2]s:\ /E /IS /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null; if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE" }
Remove-Item -Recurse -Force %[1]s; Write-VolumeCache %[2]s -ErrorAction Stop; exit 0`, guest, a.letter), 5*time.Minute)
		for name, h := range files.Tree() {
			want[name] = h
		}
	}
	remove := func(name string) {
		c.MustPS(fmt.Sprintf(`[IO.File]::Delete('%s:\%s'); Write-VolumeCache %[1]s`, a.letter, strings.ReplaceAll(name, "/", `\`)), time.Minute)
		delete(want, name)
	}
	all := make([]int, disks)
	for i := range all {
		all[i] = i
	}
	attach(all...)
	mount(0)
	// Stripes that are full of gaps: whatever is written into one keeps a neighbour that was written long before, maybe
	// while a disk was away. The stripe gets new parity then, which mustn't be made from what that disk still has.
	files := image.Files{}
	for i := range gaps {
		files[fmt.Sprintf("gaps/%04d.bin", i)] = pattern.Bytes(c.Seed, 100000+uint64(i), small)
	}
	c.Must(files.Write(c.Path("gaps")), "writing files")
	c.Must(c.G.PushTree(c.Path("gaps"), guest), "pushing files")
	_ = os.RemoveAll(c.Path("gaps"))
	c.MustPS(fmt.Sprintf(`robocopy %[1]s %[2]s:\ /E /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null; if ($LASTEXITCODE -ge 8) { throw "robocopy: $LASTEXITCODE" }
Remove-Item -Recurse -Force %[1]s; Write-VolumeCache %[2]s -ErrorAction Stop
for ($i = 0; $i -lt %[3]d; $i++) { if ($i %% 4) { [IO.File]::Delete(('%[2]s:\gaps\{0:d4}.bin' -f $i)) } }
Write-VolumeCache %[2]s -ErrorAction Stop; exit 0`, guest, a.letter, gaps), 5*time.Minute)
	for name, h := range files.Tree() {
		var i int
		if _, err := fmt.Sscanf(name, "gaps/%d.bin", &i); err != nil || i%4 == 0 {
			want[name] = h
		}
	}
	change("first")
	a.forget()
	a.expect(want, "with all disks")
	a.dismount()
	detach()

	attach(all[1:]...)
	time.Sleep(5 * time.Second)
	out := c.PS(fmt.Sprintf(`Test-Path %s:\`, a.letter), time.Minute).Stdout
	c.Expect(strings.Contains(out, "False"), "%s %s: mounted without a disk, though that isn't allowed", c.Test.ID, profile)
	detach()

	allow := func(degraded int) { // from the next mount on
		c.MustPS(fmt.Sprintf(`if (-not (Test-Path '%[1]s')) { [void](New-Item '%[1]s') }; Set-ItemProperty '%[1]s' AllowDegraded %[2]d -Type DWord`, key, degraded), time.Minute)
	}
	allow(1)
	attach(all[1:]...)
	mount(1)
	missing(1, "without a disk")
	a.expect(want, "without a disk")
	change("second")
	remove("first/f03.bin")
	for range 5 { // (it has to be well ahead of the other disk)
		c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\ahead', 'x'); Write-VolumeCache %[1]s; [IO.File]::Delete('%[1]s:\ahead'); Write-VolumeCache %[1]s`, a.letter), time.Minute)
	}
	a.forget()
	missing(1, "mounted again without a disk")
	a.expect(want, "written to without a disk")
	a.dismount()
	detach()
	_, old := superblock(c, a.images[0])
	_, now := superblock(c, a.images[1])
	c.Expect(old < now, "%s %s: the disk that was gone knows of commit %d, the others of %d", c.Test.ID, profile, old, now)

	if disks == 2 {
		// The old disk comes first, and is mounted alone. The one that knows more mustn't be taken for a part of that.
		attach(0)
		mount(0)
		attach(1)
		time.Sleep(3 * time.Second)
		missing(1, "the old disk mounted first")
		c.Expect(strings.TrimSpace(c.PS(fmt.Sprintf(`Test-Path %s:\second`, a.letter), time.Minute).Stdout) == "False", "%s %s: the old disk has the new files", c.Test.ID, profile)
		a.dismount()
		detach()
		_, after := superblock(c, a.images[1])
		c.Expect(after == now, "%s %s: the disk with the new files was written to, with commit %d over %d", c.Test.ID, profile, after, now)
	}

	scrubbed := func(when string) {
		c.Logf("%s %s, %s: %s", c.Test.ID, profile, when, lastLines(btrtest(c, "scrub", a.letter), 2))
		out := btrtest(c, "scrub", a.letter)
		c.Expect(strings.Contains(out, "SCRUB errors=0 "), "%s %s, %s: a second scrub: %s", c.Test.ID, profile, when, out)
		a.forget()
		a.expect(want, when+", after a scrub")
	}
	allow(0) // it waits for all of its disks: the old one is the first
	attach(all...)
	mount(0)
	missing(0, "with the old disk back")
	a.expect(want, "with the old disk back")
	change("third")
	a.forget()
	a.expect(want, "written to with the old disk back")
	scrubbed("the old disk back")

	// pulled out and plugged in again under a volume in use
	allow(1)
	a.forget()
	c.Detach(a.disk(0))
	time.Sleep(2 * time.Second)
	missing(1, "a disk pulled out")
	change("fourth")
	remove("second/f05.bin")
	a.expect(want, "a disk pulled out")
	attach(0)
	time.Sleep(3 * time.Second)
	missing(0, "a disk plugged in again")
	a.expect(want, "a disk plugged in again")
	change("fifth")
	scrubbed("a disk plugged in again")
	a.dismount()
	detach()
	for _, img := range a.images {
		_ = os.Remove(img)
	}
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(strings.Join(l[max(0, len(l)-n):], " "))
}
