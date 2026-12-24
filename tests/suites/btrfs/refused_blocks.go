// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B21",
		Name:    "btrfs-refused-blocks",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     refusedBlocks,
		Title: "a disk that refuses to write parts of the file system: with two copies, it goes on with the other one, and a scrub " +
			"repairs the first; with one, nothing is written any more, but the last commit is whole",
	})
}

// besidesSuperblocks cuts the superblocks' places out of ranges of the disk.
func besidesSuperblocks(ranges []nbdcache.Range) (out []nbdcache.Range) {
	for _, r := range ranges {
		for _, sb := range []int64{partOf + 64<<10, partOf + 64*mib} {
			if r.Start <= sb && sb < r.End {
				out = append(out, nbdcache.Range{Start: r.Start, End: sb})
				r.Start = sb + 4096
			}
		}
		out = append(out, r)
	}
	return
}

func refusedBlocks(c *harness.Ctx) {
	dumps := c.Bugchecks()
	write := func(a *array, name string, seed uint64) (image.Tree, string) {
		files := image.Files{name + ".bin": pattern.Bytes(c.Seed, seed, 3*mib)}
		for i := range 30 {
			files[fmt.Sprintf("%s/f%02d.bin", name, i)] = pattern.Bytes(c.Seed, seed+1+uint64(i), 50+i*3001)
		}
		dir := c.Path(name)
		c.Must(files.Write(dir), "writing files")
		defer os.RemoveAll(dir)
		c.Must(c.G.PushTree(dir, `C:\wltree21`), "pushing files")
		out := c.PS(fmt.Sprintf(`robocopy C:\wltree21 %[1]s:\ /E /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null; "copied=$($LASTEXITCODE -lt 8)"
Remove-Item -Recurse -Force C:\wltree21; %[3]s flush %[1]s | Select-Object -First 1
try { [IO.File]::WriteAllText('%[1]s:\%[2]s.txt', 'x'); "writable=True" } catch { "writable=False: $_" }`, a.letter, name, c.Tool("btrtest.exe")), 5*time.Minute).Stdout
		tree := files.Tree()
		tree[name+".txt"] = image.BytesSHA256([]byte("x"))
		return tree, strings.Join(strings.Fields(out), " ")
	}
	const allRight = "copied=True FLUSH error=0 writable=True"
	want := image.Tree{}
	good := func(a *array, name string, seed uint64) {
		tree, out := write(a, name, seed)
		c.Expect(out == allRight, "B21 %s, %s: %s", a.profile, name, out)
		for n, h := range tree {
			want[n] = h
		}
	}
	// what the disk itself holds, seen by Linux
	whole := func(a *array, when string) {
		disk, fs := c.Path("b21_medium.img"), c.Path("b21_fs.img")
		defer os.Remove(disk)
		defer os.Remove(fs)
		c.Must(a.disks[0].Medium(disk), "copying the disk")
		c.Must(image.CopyRegion(disk, partOf, fs, 0, arrayDisk, true), "copying the file system")
		c.HostCheckFS(fs, "B21 "+a.profile+", "+when)
		got := c.HostReadFS(fs)
		for n, h := range want {
			c.Expect(got[n] == h, "B21 %s, %s: Linux finds %s as %q, not %s", a.profile, when, n, got[n], h)
		}
	}

	a := newArray(c, "b21dup", "dup", 1)
	good(a, "before", 8500)
	for i, side := range copies(c, a.images[0], "") {
		name := []string{"first", "second"}[i]
		a.disks[0].FailWrites(besidesSuperblocks(side)...)
		good(a, name, uint64(8600+100*i))
		failed := a.disks[0].Stats().FailedWrites
		c.Expect(failed > 0, "B21: no write failed")
		a.expect(want, "written while the "+name+" copies are refused")
		a.forget()
		a.expect(want, "mounted while the "+name+" copies are refused")
		a.disks[0].FailWrites()
		out := btrtest(c, "scrub", a.letter)
		c.Logf("B21: %d writes to the %s copies failed; %s", failed, name, lastLines(out, 2))
		c.Expect(!strings.Contains(out, "not recovered"), "B21: scrub: %s", out)
		out = btrtest(c, "scrub", a.letter)
		c.Expect(strings.Contains(out, "SCRUB errors=0 "), "B21: a second scrub: %s", out)
	}
	good(a, "after", 8800)
	a.dismount()
	whole(a, "in the end")
	c.Detach(a.disk(0))
	a.disks[0].Stop()
	c.Must(os.Remove(a.images[0]), "removing an image")

	want = image.Tree{}
	a = newArray(c, "b21one", "single", 1)
	good(a, "before", 8900)
	a.forget()
	a.expect(want, "nothing refused")
	a.disks[0].FailWrites(besidesSuperblocks(copies(c, a.images[0], "METADATA")[0])...)
	_, out := write(a, "refused", 9000)
	c.Logf("B21: %d writes to the only copy failed: %s", a.disks[0].Stats().FailedWrites, out)
	c.Expect(!strings.Contains(out, "error=0 "), "B21: flushing succeeds, though the commit has failed: %s", out)
	c.Expect(strings.Contains(out, "writable=False"), "B21: a volume that can't write its trees goes on: %s", out)
	again := btrtest(c, "flush", a.letter)
	c.Expect(!strings.Contains(again, "error=0"), "B21: flushing again succeeds, though the commit has failed: %s", again)
	a.expect(want, "after a commit that failed")
	whole(a, "after a commit that failed")
	a.disks[0].FailWrites()
	c.PS(fmt.Sprintf(`fsutil volume dismount %[1]s:; for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }`, a.letter), 2*time.Minute)
	a.expect(want, "mounted again after a commit that failed")
	good(a, "again", 9100)
	a.forget()
	a.expect(want, "written to again")
	a.dismount()
	whole(a, "written to again")
	c.Detach(a.disk(0))
	a.disks[0].Stop()
	c.ExpectNoNewBugchecks(dumps)
}
