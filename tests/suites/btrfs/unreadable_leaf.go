// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B22",
		Name:    "btrfs-unreadable-leaf",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     unreadableLeaf,
		Title: "one block of the file system's tree can't be read: the file whose extents are in it gives an error, not zeros, the folder " +
			"whose names are in it isn't listed in part, nothing new takes the number of a file that can't be seen, and a balance stops",
	})
}

// leaf is a block at the lowest level of a tree: which items it has, and where it is on the disk.
type leaf struct {
	disk  int64
	items map[string]int // "257 EXTENT_DATA": 200
	total int
}

// leaves returns those of a tree, in their order, of a file system on one disk with one copy of everything.
func (a *array) leaves(tree string) (all []*leaf) {
	c, fs := a.c, a.medium(0)

	defer os.Remove(fs)

	chunks := chunkTree(c, fs)
	lines, err := btrfsfs.DumpTree(tree, fs)

	c.Must(err, "reading tree %s", tree)

	for _, l := range lines {
		var n int
		var at int64
		l = strings.TrimSpace(l)

		if _, err := fmt.Sscanf(l, "leaf %d items %d", &at, &n); err == nil {
			i := slices.IndexFunc(chunks, func(k btrfsfs.Chunk) bool { return k.Logical <= at && at < k.Logical+k.Length })

			c.Expect(i >= 0, "no chunk has the block at %d", at)

			all = append(all, &leaf{disk: partOf + chunks[i].Stripes[0].Start + at - chunks[i].Logical, items: map[string]int{}})
		} else if strings.HasPrefix(l, "item ") && len(all) > 0 {
			_, key, _ := strings.Cut(l, "(")

			if f := strings.Fields(key); len(f) >= 3 {
				last := all[len(all)-1]
				last.items[f[0]+" "+f[1]]++
				last.total++
			}
		}
	}

	return
}

func (a *array) failLeaf(l *leaf) {
	a.disks[0].FailReads(nbdcache.Range{Start: l.disk, End: l.disk + nodeSize})
}

// fullLeaf returns the leaf in the middle of those that have nothing but items of one file and one kind.
func fullLeaf(c *harness.Ctx, all []*leaf, kind string) *leaf {
	var found []*leaf

	for _, l := range all {
		for k, n := range l.items {
			if n == l.total && strings.HasSuffix(k, " "+kind) {
				found = append(found, l)
			}
		}
	}

	c.Expect(len(found) > 2, "only %d of %d leaves are full of %s", len(found), len(all), kind)

	return found[len(found)/2]
}

// leafTest is a file system with a file in many extents and a folder of many files.
type leafTest struct {
	*array
	hash, count string // of the file, and how many files the folder has
}

func unreadableLeaf(c *harness.Ctx) {
	const blocks, names = 1500, 900
	a := &leafTest{array: newArray(c, "b22", "single", 1), count: fmt.Sprint(names)}

	c.MustRunPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$f = [IO.File]::Create('%[1]s:\many.bin'); fsutil sparse setflag %[1]s:\many.bin | Out-Null
$b = New-Object byte[] 4096; $r = New-Object Random %[2]d
for ($i = 0; $i -lt %[3]d; $i++) { $r.NextBytes($b); $f.Position = $i * 8192; $f.Write($b, 0, 4096) }
$f.Close()
New-Item -ItemType Directory %[1]s:\names | Out-Null
for ($i = 0; $i -lt %[4]d; $i++) { [IO.File]::WriteAllText(('%[1]s:\names\a file with a rather long name, number {0:d4}.txt' -f $i), "$i") }`,
		a.letter, c.Seed&0xffffff, blocks, names), 10*time.Minute)

	a.forget()

	a.hash, _ = a.look()

	c.Expect(len(a.hash) == 64, "B22: before anything fails, the file reads as %q", a.hash)
	a.whole("before anything fails")

	all := a.leaves("5")

	c.Logf("B22: the tree has %d leaves", len(all))
	a.withoutLeaf("a file's extents", fullLeaf(c, all, "EXTENT_DATA"), "ERROR", a.count)
	a.withoutLeaf("a folder's names", fullLeaf(c, all, "DIR_INDEX"), "", "ERROR")
	a.withoutLeaf("the end of the tree", all[len(all)-1], "", a.count)

	// Nor may anything be moved whose users can't all be found.
	extents := a.leaves("2")

	c.Expect(len(extents) > 4, "B22: the tree of the extents has only %d leaves", len(extents))

	for _, i := range []int{len(extents) / 3, len(extents) - 1} {
		a.balanceWithout(extents[i], fmt.Sprintf("block %d of %d of the list of extents", i+1, len(extents)))
	}

	btrtest(c, "balance", a.letter)
	a.forget()
	a.whole("after a balance")
	a.dismount()
	a.checkMedium("in the end")
	a.remove(0)
}

// look reads the file and lists the folder: the hash and the number of files, or "ERROR".
func (a *leafTest) look() (hash, count string) {
	out := a.c.RunPS(fmt.Sprintf(`try { $s = [IO.File]::OpenRead('%[1]s:\many.bin'); (([Security.Cryptography.SHA256]::Create().ComputeHash($s)) | ForEach-Object { $_.ToString('x2') }) -join ''; $s.Close() } catch { 'ERROR' }
try { "$([IO.Directory]::GetFiles('%[1]s:\names').Count)" } catch { 'ERROR' }`, a.letter), 5*time.Minute).Stdout

	f := strings.Fields(out)

	a.c.Expect(len(f) == 2, "B22: looking at the files: %s", out)

	return f[0], f[1]
}

func (a *leafTest) whole(when string) {
	h, n := a.look()

	a.c.Expect(h == a.hash && n == a.count, "B22, %s: %s, not %s; %s files, not %s", when, h, a.hash, n, a.count)
}

// checkMedium expects the disk to hold a whole file system, whatever has failed.
func (a *leafTest) checkMedium(when string) {
	fs := a.medium(0)

	defer os.Remove(fs)

	a.c.HostCheckFS(fs, "B22, "+when)
}

// withoutLeaf makes a block of the file system's tree unreadable. What the file reads as and how many files the folder
// has must be right or an error; hash ("": either of them) and count say which.
func (a *leafTest) withoutLeaf(what string, l *leaf, hash, count string) {
	c := a.c
	before := a.failed()

	a.failLeaf(l)
	a.forget()

	// twice: what has failed once mustn't be there in part the second time
	for i := range 2 {
		h, n := a.look()

		c.Logf("B22, %s: the file: %.16s, the folder: %s", what, h, n)
		c.Expect(h == "ERROR" || h == a.hash, "B22, %s, reading %d: the file has other contents: %s, not %s", what, i+1, h, a.hash)
		c.Expect(hash == "" || h == hash, "B22, %s, reading %d: the file reads as %s", what, i+1, h)
		c.Expect(n == count, "B22, %s, reading %d: listing the folder: %s, not %s", what, i+1, n, count)
	}

	if what == "the end of the tree" {
		out := strings.TrimSpace(c.RunPS(fmt.Sprintf(`try { [IO.File]::WriteAllText('%s:\new.txt', 'x'); 'written' } catch { 'refused' }`, a.letter), time.Minute).Stdout)

		c.Expect(out == "refused", "B22: a file is made, though it isn't known which numbers are free: %s", out)
	}

	c.Expect(a.failed() > before, "B22, %s: no read failed", what)
	a.works()
	a.forget()
	a.whole(what + " can be read again")
	c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\after.txt', 'x'); Remove-Item %[1]s:\after.txt; Write-VolumeCache %[1]s`, a.letter), time.Minute)
	a.checkMedium(what)
}

// balanceWithout runs a balance that can't read a block of the list of extents, and must stop.
func (a *leafTest) balanceWithout(l *leaf, what string) {
	before := a.failed()

	a.forget() // (it couldn't be mounted later: what's used of each chunk is in this tree, too)
	a.failLeaf(l)

	out, ok := tryBtrtest(a.c, "balance", a.letter)

	a.c.Logf("B22, %s: %s", what, lastLines(out, 1))
	a.c.Expect(!ok, "B22, %s: the balance says that all went well", what)
	a.c.Expect(a.failed() > before, "B22, %s: no read failed", what)
	a.works()
	a.forgetFailed()
	a.whole(what + " can be read again")
	a.checkMedium(what)
}
