// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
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

func refusedBlocks(c *harness.Ctx) {
	twoCopies(c)
	oneCopy(c)
}

// refusingArray is an array on one disk that refuses writes, and what should be on it.
type refusingArray struct {
	*array
	want image.Tree
}

func newRefusingArray(c *harness.Ctx, id, profile string) *refusingArray {
	return &refusingArray{array: newArray(c, id, profile, 1), want: image.Tree{}}
}

// tryWrite writes files, which may fail: what they are, and how it went.
func (a *refusingArray) tryWrite(name string, seed uint64) (image.Tree, string) {
	c := a.c
	files := image.Files{name + ".bin": pattern.Bytes(c.Seed, seed, 3*mib)}

	for i := range 30 {
		files[fmt.Sprintf("%s/f%02d.bin", name, i)] = pattern.Bytes(c.Seed, seed+1+uint64(i), 50+i*3001)
	}

	dir := c.Path(name)

	c.Must(files.Write(dir), "writing files")

	defer os.RemoveAll(dir)

	c.Must(c.Guest.PushTree(dir, `C:\wltree21`), "pushing files")

	out := c.RunPS(fmt.Sprintf(`robocopy C:\wltree21 %[1]s:\ /E /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null; "copied=$($LASTEXITCODE -lt 8)"
Remove-Item -Recurse -Force C:\wltree21; %[3]s flush %[1]s | Select-Object -First 1
try { [IO.File]::WriteAllText('%[1]s:\%[2]s.txt', 'x'); "writable=True" } catch { "writable=False: $_" }`, a.letter, name, c.Tool("btrtest.exe")), 5*time.Minute).Stdout

	files[name+".txt"] = []byte("x")

	return files.Tree(), oneLine(out)
}

// write is tryWrite where nothing may fail.
func (a *refusingArray) write(name string, seed uint64) {
	files, out := a.tryWrite(name, seed)

	a.c.Expect(out == "copied=True FLUSH error=0 writable=True", "B21 %s, %s: %s", a.profile, name, out)
	maps.Copy(a.want, files)
}

// reread expects all files, before and after a new mount.
func (a *refusingArray) reread(when string) {
	a.expect(a.want, when)
	a.forget()
	a.expect(a.want, when+", mounted again")
}

// whole has Linux look at what the disk itself holds.
func (a *refusingArray) whole(when string) {
	fs := a.medium(0)

	defer os.Remove(fs)

	expectHostFiles(a.c, fs, a.want, a.profile+", "+when)
}

func twoCopies(c *harness.Ctx) {
	a := newRefusingArray(c, "b21dup", "dup")

	a.write("before", 8500)

	for i, side := range a.copies("") {
		name := []string{"first", "second"}[i]

		a.disks[0].FailWrites(besidesSuperblocks(side)...)
		a.write(name, uint64(8600+100*i))

		failed := a.disks[0].Stats().FailedWrites

		c.Expect(failed > 0, "B21: no write failed")
		a.reread("written while the " + name + " copies are refused")
		a.disks[0].FailWrites()

		out := btrtest(c, "scrub", a.letter)

		c.Logf("B21: %d writes to the %s copies failed; %s", failed, name, lastLines(out, 2))
		c.Expect(!strings.Contains(out, "not recovered"), "B21: scrub: %s", out)
		expectClean(c, a.letter, "after the "+name+" copies were repaired")
	}

	a.write("after", 8800)
	a.dismount()
	a.whole("in the end")
	a.remove(0)
}

func oneCopy(c *harness.Ctx) {
	a := newRefusingArray(c, "b21one", "single")

	a.write("before", 8900)
	a.reread("nothing refused")
	a.disks[0].FailWrites(besidesSuperblocks(a.copies("METADATA")[0])...)

	_, out := a.tryWrite("refused", 9000)

	c.Logf("B21: %d writes to the only copy failed: %s", a.disks[0].Stats().FailedWrites, out)
	c.Expect(!strings.Contains(out, "error=0 "), "B21: flushing succeeds, though the commit has failed: %s", out)
	c.Expect(strings.Contains(out, "writable=False"), "B21: a volume that can't write its trees goes on: %s", out)

	again := btrtest(c, "flush", a.letter)

	c.Expect(!strings.Contains(again, "error=0"), "B21: flushing again succeeds, though the commit has failed: %s", again)
	a.expect(a.want, "after a commit that failed")
	a.whole("after a commit that failed")

	a.disks[0].FailWrites()
	a.forgetFailed()
	a.expect(a.want, "mounted again after a commit that failed")
	a.write("again", 9100)
	a.reread("written to again")
	a.dismount()
	a.whole("written to again")
	a.remove(0)
}
