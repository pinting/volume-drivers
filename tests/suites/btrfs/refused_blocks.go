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
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	register(harness.Test{
		ID:      "B21",
		Name:    "btrfs-refused-blocks",
		OnlyEnc: "none",
		Run:     testRefusedBlocks,
		Title: "a disk that refuses to write parts of the file system: with two copies, it goes on with the other one, and a scrub " +
			"repairs the first; with one, nothing is written any more, but the last commit is whole",
	})
}

func testRefusedBlocks(c *harness.Ctx) {
	checkTwoCopies(c)
	checkOneCopy(c)
}

// refusingArray is an array on one disk that can refuse writes, along with what should be on it.
type refusingArray struct {
	*array
	want image.Tree
}

func newRefusingArray(c *harness.Ctx, id, profile string) *refusingArray {
	return &refusingArray{array: newArray(c, id, profile, 1), want: image.Tree{}}
}

const tryWriteScript = `
robocopy C:\wltree21 {{l}}:\ /E /R:0 /W:0 /NFL /NDL /NJH /NP | Out-Null
"copied=$($LASTEXITCODE -lt 8)"
Remove-Item -Recurse -Force C:\wltree21
{{tool}} flush {{l}} | Select-Object -First 1
try { [IO.File]::WriteAllText('{{l}}:\{{name}}.txt', 'x'); "writable=True" } catch { "writable=False: $_" }`

// tryWrite writes files, which is allowed to fail. It returns the files and the output.
func (a *refusingArray) tryWrite(name string, seed uint64) (image.Tree, string) {
	files := image.Files{name + ".bin": pattern.Bytes(a.c.Seed, seed, 3*mib)}

	for i := range 30 {
		files[fmt.Sprintf("%s/f%02d.bin", name, i)] = pattern.Bytes(a.c.Seed, seed+1+uint64(i), 50+i*3001)
	}

	dir := a.c.Path(name)

	a.c.Must(files.Write(dir), "writing files")

	defer os.RemoveAll(dir)

	a.c.Must(a.c.Guest.PushTree(dir, `C:\wltree21`), "pushing files")

	script := renderPS(tryWriteScript, a.letter, "name", name, "tool", a.c.Tool("btrtest.exe"))
	out := a.c.RunPS(script, 5*time.Minute).Stdout
	files[name+".txt"] = []byte("x")

	return files.Hash(), joinLines(out)
}

// writeFiles does the same as tryWrite, but it isn't allowed to fail.
func (a *refusingArray) writeFiles(name string, seed uint64) {
	files, out := a.tryWrite(name, seed)

	a.c.Expect(out == "copied=True FLUSH error=0 writable=True", "%s %s, %s: %s", a.c.Test.ID, a.profile, name, out)
	maps.Copy(a.want, files)
}

// checkReread checks all files, both before and after mounting the volume again.
func (a *refusingArray) checkReread(when string) {
	a.checkFiles(a.want, when)
	a.remount()
	a.checkFiles(a.want, when+", mounted again")
}

// checkMedium makes Linux check what's on the disk itself.
func (a *refusingArray) checkMedium(when string) {
	fs := a.copyMedium(0)

	defer os.Remove(fs)

	checkHostFiles(a.c, fs, a.want, a.profile+", "+when)
}

func checkTwoCopies(c *harness.Ctx) {
	a := newRefusingArray(c, "b21dup", "dup")

	a.writeFiles("before", 8500)

	for i, side := range a.findCopies("") {
		a.checkRefusedSide(side, []string{"first", "second"}[i], uint64(8600+100*i))
	}

	a.writeFiles("after", 8800)
	a.dismount()
	a.checkMedium("in the end")
	a.removeDisk(0)
}

// checkRefusedSide makes the disk refuse writes to one copy of everything for a while.
func (a *refusingArray) checkRefusedSide(side []nbdcache.Range, name string, seed uint64) {
	a.disks[0].FailWrites(cutSuperblocks(side)...)
	a.writeFiles(name, seed)

	failed := a.disks[0].Stats().FailedWrites

	a.c.Expect(failed > 0, "B21: no write failed")
	a.checkReread("written while the " + name + " copies are refused")
	a.disks[0].FailWrites()

	out := runTool(a.c, "scrub", a.letter)

	a.c.Logf("B21: %d writes to the %s copies failed; %s", failed, name, getLastLines(out, 2))
	a.c.Expect(!strings.Contains(out, "not recovered"), "B21: scrub: %s", out)
	checkClean(a.c, a.letter, "after the "+name+" copies were repaired")
}

func checkOneCopy(c *harness.Ctx) {
	a := newRefusingArray(c, "b21one", "single")

	a.writeFiles("before", 8900)
	a.checkReread("nothing refused")
	a.disks[0].FailWrites(cutSuperblocks(a.findCopies("METADATA")[0])...)

	_, out := a.tryWrite("refused", 9000)

	c.Logf("B21: %d writes to the only copy failed: %s", a.disks[0].Stats().FailedWrites, out)
	c.Expect(!strings.Contains(out, "error=0 "), "B21: flushing succeeds, though the commit has failed: %s", out)
	c.Expect(strings.Contains(out, "writable=False"), "B21: a volume that can't write its trees goes on: %s", out)

	again := runTool(c, "flush", a.letter)

	c.Expect(!strings.Contains(again, "error=0"),
		"B21: flushing again succeeds, though the commit has failed: %s", again)

	a.checkFiles(a.want, "after a commit that failed")
	a.checkMedium("after a commit that failed")
	a.disks[0].FailWrites()
	a.remountFailed()
	a.checkFiles(a.want, "mounted again after a commit that failed")
	a.writeFiles("again", 9100)
	a.checkReread("written to again")
	a.dismount()
	a.checkMedium("written to again")
	a.removeDisk(0)
}
