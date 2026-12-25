// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B22",
		Name:    "btrfs-unreadable-leaf",
		OnlyEnc: "none",
		Run:     testUnreadableLeaf,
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

// readLeaves returns those of a tree, in their order, of a file system on one disk with one copy of everything.
func (a *array) readLeaves(tree string) []*leaf {
	fs := a.copyMedium(0)

	defer os.Remove(fs)

	chunks := readChunks(a.c, fs)
	lines, err := btrfsfs.DumpTree(tree, fs)

	a.c.Must(err, "reading tree %s", tree)

	var leaves []*leaf

	for _, line := range lines {
		line = strings.TrimSpace(line)

		var (
			address int64
			count   int
		)

		if _, err := fmt.Sscanf(line, "leaf %d items %d", &address, &count); err == nil {
			leaves = append(leaves, &leaf{disk: findOnDisk(a.c, chunks, address), items: map[string]int{}})
		} else if strings.HasPrefix(line, "item ") && len(leaves) > 0 {
			leaves[len(leaves)-1].addItem(line)
		}
	}

	return leaves
}

// addItem counts an item, as "item 0 key (257 EXTENT_DATA 0) itemoff ..." shows it.
func (l *leaf) addItem(line string) {
	_, key, _ := strings.Cut(line, "(")
	parts := strings.Fields(key)

	if len(parts) >= 3 {
		l.items[parts[0]+" "+parts[1]]++
		l.total++
	}
}

// findOnDisk returns where on the disk a logical address is.
func findOnDisk(c *harness.Ctx, chunks []btrfsfs.Chunk, address int64) int64 {
	i := slices.IndexFunc(chunks, func(chunk btrfsfs.Chunk) bool {
		return chunk.Logical <= address && address < chunk.Logical+chunk.Length
	})

	c.Expect(i >= 0, "no chunk has the block at %d", address)

	return partOf + chunks[i].Stripes[0].Start + address - chunks[i].Logical
}

func (a *array) failLeaf(l *leaf) {
	a.disks[0].FailReads(nbdcache.Range{Start: l.disk, End: l.disk + nodeSize})
}

// findFullLeaf returns the leaf in the middle of those that have nothing but items of one file and one kind.
func findFullLeaf(c *harness.Ctx, all []*leaf, kind string) *leaf {
	var full []*leaf

	for _, l := range all {
		for key, count := range l.items {
			if count == l.total && strings.HasSuffix(key, " "+kind) {
				full = append(full, l)
			}
		}
	}

	c.Expect(len(full) > 2, "only %d of %d leaves are full of %s", len(full), len(all), kind)

	return full[len(full)/2]
}

const (
	leafBlocks = 1500 // of the file, each an extent of its own
	leafNames  = 900  // files in the folder
)

const makeLeavesScript = `
$ErrorActionPreference = 'Stop'
$f = [IO.File]::Create('{{l}}:\many.bin')
fsutil sparse setflag {{l}}:\many.bin | Out-Null
$b = New-Object byte[] 4096
$r = New-Object Random {{seed}}
for ($i = 0; $i -lt {{blocks}}; $i++) { $r.NextBytes($b); $f.Position = $i * 8192; $f.Write($b, 0, 4096) }
$f.Close()
New-Item -ItemType Directory {{l}}:\names | Out-Null
for ($i = 0; $i -lt {{names}}; $i++) {
    [IO.File]::WriteAllText(('{{l}}:\names\a file with a rather long name, number {0:d4}.txt' -f $i), "$i")
}`

// leafContents is what the file reads as (its hash) and how many files the folder has, or "ERROR".
type leafContents struct {
	hash  string
	count string
}

// leafTest is a file system with a file in many extents and a folder of many files.
type leafTest struct {
	*array
	want leafContents
}

func testUnreadableLeaf(c *harness.Ctx) {
	a := &leafTest{array: newArray(c, "b22", "single", 1)}
	script := renderPS(makeLeavesScript, a.letter, "seed", c.Seed&0xffffff, "blocks", leafBlocks, "names", leafNames)

	c.MustRunPS(script, 10*time.Minute)
	a.remount()

	a.want = a.readContents()

	c.Expect(len(a.want.hash) == 64 && a.want.count == strconv.Itoa(leafNames),
		"B22: before anything fails: %+v", a.want)

	all := a.readLeaves("5")

	c.Logf("B22: the tree has %d leaves", len(all))
	a.checkWithoutLeaf("a file's extents", findFullLeaf(c, all, "EXTENT_DATA"), leafContents{hash: "ERROR", count: a.want.count})
	a.checkWithoutLeaf("a folder's names", findFullLeaf(c, all, "DIR_INDEX"), leafContents{count: "ERROR"})
	a.checkWithoutLeaf("the end of the tree", all[len(all)-1], leafContents{count: a.want.count})
	a.checkBalances()
	a.dismount()
	a.checkMedium("in the end")
	a.removeDisk(0)
}

const readContentsScript = `
try {
    $s = [IO.File]::OpenRead('{{l}}:\many.bin')
    ([Security.Cryptography.SHA256]::Create().ComputeHash($s) | ForEach-Object { $_.ToString('x2') }) -join ''
    $s.Close()
} catch {
    'ERROR'
}
try { "$([IO.Directory]::GetFiles('{{l}}:\names').Count)" } catch { 'ERROR' }`

// readContents reads the file and lists the folder.
func (a *leafTest) readContents() leafContents {
	out := a.c.RunPS(renderPS(readContentsScript, a.letter), 5*time.Minute).Stdout
	lines := strings.Fields(out)

	a.c.Expect(len(lines) == 2, "B22: looking at the files: %s", out)

	return leafContents{hash: lines[0], count: lines[1]}
}

func (a *leafTest) checkAll(when string) {
	got := a.readContents()

	a.c.Expect(got == a.want, "B22, %s: %+v, not %+v", when, got, a.want)
}

// checkMedium expects the disk to hold a whole file system, whatever has failed.
func (a *leafTest) checkMedium(when string) {
	fs := a.copyMedium(0)

	defer os.Remove(fs)

	a.c.HostCheckFS(fs, "B22, "+when)
}

// checkWithoutLeaf makes a block of the file system's tree unreadable. What the file reads as and how many files the
// folder has must be right or an error; want says which (no hash: either of them).
func (a *leafTest) checkWithoutLeaf(what string, l *leaf, want leafContents) {
	before := a.countFailedReads()

	a.failLeaf(l)
	a.remount()

	// twice: what has failed once mustn't be there in part the second time
	for i := range 2 {
		got := a.readContents()
		when := fmt.Sprintf("B22, %s, reading %d", what, i+1)

		a.c.Logf("%s: the file: %.16s, the folder: %s", when, got.hash, got.count)
		a.c.Expect(got.hash == "ERROR" || got.hash == a.want.hash,
			"%s: the file has other contents: %s, not %s", when, got.hash, a.want.hash)

		a.c.Expect(want.hash == "" || got.hash == want.hash, "%s: the file reads as %s", when, got.hash)
		a.c.Expect(got.count == want.count, "%s: listing the folder: %s, not %s", when, got.count, want.count)
	}

	if what == "the end of the tree" {
		a.checkNoNewFile()
	}

	a.c.Expect(a.countFailedReads() > before, "B22, %s: no read failed", what)
	a.repairDisks()
	a.remount()
	a.checkAll(what + " can be read again")
	a.c.MustRunPS(renderPS(`[IO.File]::WriteAllText('{{l}}:\after.txt', 'x')
Remove-Item {{l}}:\after.txt
Write-VolumeCache {{l}}`, a.letter), time.Minute)

	a.checkMedium(what)
}

// checkNoNewFile: which numbers are free isn't known without the end of the tree.
func (a *leafTest) checkNoNewFile() {
	script := `try { [IO.File]::WriteAllText('{{l}}:\new.txt', 'x'); 'written' } catch { 'refused' }`
	out := strings.TrimSpace(a.c.RunPS(renderPS(script, a.letter), time.Minute).Stdout)

	a.c.Expect(out == "refused", "B22: a file is made, though it isn't known which numbers are free: %s", out)
}

// checkBalances: nor may anything be moved whose users can't all be found.
func (a *leafTest) checkBalances() {
	extents := a.readLeaves("2")

	a.c.Expect(len(extents) > 4, "B22: the tree of the extents has only %d leaves", len(extents))

	for _, i := range []int{len(extents) / 3, len(extents) - 1} {
		a.checkBalanceWithout(extents[i], fmt.Sprintf("block %d of %d of the list of extents", i+1, len(extents)))
	}

	runTool(a.c, "balance", a.letter)
	a.remount()
	a.checkAll("after a balance")
}

// checkBalanceWithout runs a balance that can't read a block of the list of extents, and must stop.
func (a *leafTest) checkBalanceWithout(l *leaf, what string) {
	before := a.countFailedReads()

	a.remount() // (it couldn't be mounted later: what's used of each chunk is in this tree, too)
	a.failLeaf(l)

	out, ok := tryTool(a.c, "balance", a.letter)

	a.c.Logf("B22, %s: %s", what, getLastLines(out, 1))
	a.c.Expect(!ok, "B22, %s: the balance says that all went well", what)
	a.c.Expect(a.countFailedReads() > before, "B22, %s: no read failed", what)
	a.repairDisks()
	a.remountFailed()
	a.checkAll(what + " can be read again")
	a.checkMedium(what)
}
