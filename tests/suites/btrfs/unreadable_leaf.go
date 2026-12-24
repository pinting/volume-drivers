// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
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

const nodeSize = 16384

// leaf is a block at the lowest level of a tree: which items it has, and where it is on the disk.
type leaf struct {
	disk  int64
	items map[string]int // "257 EXTENT_DATA": 200
	total int
}

// leaves returns those of a tree, in their order, of a file system on one disk with one copy of everything.
func leaves(c *harness.Ctx, a *array, tree string) (all []*leaf) {
	disk, fs := c.Path("leaves_disk.img"), c.Path("leaves_fs.img")
	defer os.Remove(disk)
	defer os.Remove(fs)
	c.Must(a.disks[0].Medium(disk), "copying the disk")
	c.Must(image.CopyRegion(disk, partOf, fs, 0, arrayDisk, true), "copying the file system")
	dump := func(tree string) []string {
		r, err := hostexec.Run(nil, 0, "btrfs", "inspect-internal", "dump-tree", "-t", tree, fs)
		c.Must(err, "reading tree %s", tree)
		c.Expect(r.Code == 0, "reading tree %s: %s", tree, report.Tail(r.Output(), 1000))
		return strings.Split(r.Output(), "\n")
	}
	type chunk struct{ logical, length, disk int64 }
	var chunks []chunk
	for _, l := range dump("chunk") {
		var n int
		var v int64
		l = strings.TrimSpace(l)
		if _, err := fmt.Sscanf(l, "item %d key (FIRST_CHUNK_TREE CHUNK_ITEM %d)", &n, &v); err == nil {
			chunks = append(chunks, chunk{logical: v})
		} else if _, err := fmt.Sscanf(l, "length %d", &v); err == nil && len(chunks) > 0 {
			chunks[len(chunks)-1].length = v
		} else if _, err := fmt.Sscanf(l, "stripe 0 devid 1 offset %d", &v); err == nil && len(chunks) > 0 {
			chunks[len(chunks)-1].disk = v
		}
	}
	var last *leaf
	for _, l := range dump(tree) {
		var n int
		var v int64
		l = strings.TrimSpace(l)
		if _, err := fmt.Sscanf(l, "leaf %d items %d", &v, &n); err == nil {
			last = &leaf{items: map[string]int{}}
			for _, k := range chunks {
				if k.logical <= v && v < k.logical+k.length {
					last.disk = partOf + k.disk + v - k.logical
				}
			}
			c.Expect(last.disk != 0, "no chunk has the block at %d", v)
			all = append(all, last)
		} else if strings.HasPrefix(l, "item ") && last != nil {
			_, key, _ := strings.Cut(l, "(")
			if f := strings.Fields(key); len(f) >= 3 {
				last.items[f[0]+" "+f[1]]++
				last.total++
			}
		}
	}
	return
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

func unreadableLeaf(c *harness.Ctx) {
	dumps := c.Bugchecks()
	const blocks, names = 1500, 900
	a := newArray(c, "b22", "single", 1)
	c.MustPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$f = [IO.File]::Create('%[1]s:\many.bin'); fsutil sparse setflag %[1]s:\many.bin | Out-Null
$b = New-Object byte[] 4096; $r = New-Object Random %[2]d
for ($i = 0; $i -lt %[3]d; $i++) { $r.NextBytes($b); $f.Position = $i * 8192; $f.Write($b, 0, 4096) }
$f.Close()
New-Item -ItemType Directory %[1]s:\names | Out-Null
for ($i = 0; $i -lt %[4]d; $i++) { [IO.File]::WriteAllText(('%[1]s:\names\a file with a rather long name, number {0:d4}.txt' -f $i), "$i") }`,
		a.letter, c.Seed&0xffffff, blocks, names), 10*time.Minute)

	hash := func() string {
		return strings.TrimSpace(c.PS(fmt.Sprintf(`try { $s = [IO.File]::OpenRead('%[1]s:\many.bin'); (([Security.Cryptography.SHA256]::Create().ComputeHash($s)) | ForEach-Object { $_.ToString('x2') }) -join ''; $s.Close() } catch { 'ERROR' }`,
			a.letter), 5*time.Minute).Stdout)
	}
	list := func() string {
		return strings.TrimSpace(c.PS(fmt.Sprintf(`try { "$([IO.Directory]::GetFiles('%[1]s:\names').Count)" } catch { 'ERROR' }`, a.letter), 5*time.Minute).Stdout)
	}
	// whatever has failed: what the disk holds is a whole file system
	check := func(when string) {
		disk, fs := c.Path("b22_medium.img"), c.Path("b22_fs.img")
		defer os.Remove(disk)
		defer os.Remove(fs)
		c.Must(a.disks[0].Medium(disk), "copying the disk")
		c.Must(image.CopyRegion(disk, partOf, fs, 0, arrayDisk, true), "copying the file system")
		c.HostCheckFS(fs, "B22, "+when)
	}
	a.forget()
	want, count := hash(), fmt.Sprint(names)
	c.Expect(len(want) == 64 && list() == count, "B22: before anything fails: %q, %s files", want, list())
	all := leaves(c, a, "5")
	c.Logf("B22: the tree has %d leaves", len(all))

	for _, p := range []struct {
		what string
		leaf *leaf
	}{
		{"a file's extents", fullLeaf(c, all, "EXTENT_DATA")},
		{"a folder's names", fullLeaf(c, all, "DIR_INDEX")},
		{"the end of the tree", all[len(all)-1]},
	} {
		before := a.failed()
		a.disks[0].FailReads(nbdcache.Range{Start: p.leaf.disk, End: p.leaf.disk + nodeSize})
		a.forget()
		// twice: what has failed once mustn't be there in part the second time
		for i := range 2 {
			h, n := hash(), list()
			c.Logf("B22, %s: the file: %.16s, the folder: %s", p.what, h, n)
			c.Expect(h == "ERROR" || h == want, "B22, %s, reading %d: the file has other contents: %s, not %s", p.what, i+1, h, want)
			c.Expect(n == "ERROR" || n == count, "B22, %s, reading %d: %s of the folder's %s files are listed", p.what, i+1, n, count)
			c.Expect(p.what != "a file's extents" || h == "ERROR", "B22: the file is read, though its extents are unknown")
			c.Expect((n == "ERROR") == (p.what == "a folder's names"), "B22, %s, reading %d: listing the folder: %s", p.what, i+1, n)
		}
		if p.what == "the end of the tree" {
			out := strings.TrimSpace(c.PS(fmt.Sprintf(`try { [IO.File]::WriteAllText('%s:\new.txt', 'x'); 'written' } catch { 'refused' }`, a.letter), time.Minute).Stdout)
			c.Expect(out == "refused", "B22: a file is made, though it isn't known which numbers are free: %s", out)
		}
		c.Expect(a.failed() > before, "B22, %s: no read failed", p.what)
		a.works()
		a.forget()
		h, n := hash(), list()
		c.Expect(h == want && n == count, "B22, %s can be read again: %s, not %s; %s files, not %s", p.what, h, want, n, count)
		c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\after.txt', 'x'); Remove-Item %[1]s:\after.txt; Write-VolumeCache %[1]s`, a.letter), time.Minute)
		check(p.what)
	}

	// Nor may anything be moved whose users can't all be found.
	extents := leaves(c, a, "2")
	c.Expect(len(extents) > 4, "B22: the tree of the extents has only %d leaves", len(extents))
	for _, i := range []int{len(extents) / 3, len(extents) - 1} {
		at := fmt.Sprintf("block %d of %d of the list of extents", i+1, len(extents))
		before := a.failed()
		a.forget() // (it couldn't be mounted later: what's used of each chunk is in this tree, too)
		a.disks[0].FailReads(nbdcache.Range{Start: extents[i].disk, End: extents[i].disk + nodeSize})
		out := c.PS(fmt.Sprintf(`cmd /c "%s balance %s 2>&1"`, c.Tool("btrtest.exe"), a.letter), 10*time.Minute).Stdout
		c.Logf("B22, %s: %s", at, lastLines(out, 1))
		c.Expect(!strings.Contains(out, "BALANCE_OK"), "B22, %s: the balance says that all went well", at)
		c.Expect(a.failed() > before, "B22, %s: no read failed", at)
		a.works()
		c.PS(fmt.Sprintf(`fsutil volume dismount %[1]s:; for ($i = 0; $i -lt 30 -and -not (Test-Path %[1]s:\); $i++) { Start-Sleep 1 }`, a.letter), 2*time.Minute)
		h, n := hash(), list()
		c.Expect(h == want && n == count, "B22, %s can be read again: %s, not %s; %s files, not %s", at, h, want, n, count)
		check(at)
	}
	btrtest(c, "balance", a.letter)
	a.forget()
	h, n := hash(), list()
	c.Expect(h == want && n == count, "B22, after a balance: %s, not %s; %s files, not %s", h, want, n, count)
	a.dismount()
	check("in the end")
	c.Detach(a.disk(0))
	a.disks[0].Stop()
	c.ExpectNoNewBugchecks(dumps)
}
