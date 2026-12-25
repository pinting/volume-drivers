// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:         "B30",
		Name:       "btrfs-crafted",
		OnlyFS:     "btrfs",
		OnlyEnc:    "luks",
		OnlyEncWhy: "the volume may not mount at all, which only WinLUKS' volumes show without failing",
		Run:        crafted,
		Title: "a disk whose metadata is wrong although its checksums are right, as somebody made it: whatever of it is wrong, " +
			"Windows neither crashes nor hangs, and lets go of the disk",
	})
}

// treeBlock is a block of metadata, and where its copies are in the file system.
type treeBlock struct {
	data []byte
	at   []int64
}

// treeBlocks finds the metadata that is in use (more or less: also what the last commits have left).
func treeBlocks(fs []byte) (blocks []*treeBlock) {
	fsid := fs[0x10020:0x10030]
	known := map[string]*treeBlock{}

	for off := int64(1 << 20); off+nodeSize <= int64(len(fs)); off += 4096 {
		b := fs[off : off+nodeSize]

		if !bytes.Equal(b[0x20:0x30], fsid) || crc32c(b[32:]) != binary.LittleEndian.Uint32(b) {
			continue
		}

		if t := known[string(b[:headerSize])]; t != nil {
			t.at = append(t.at, off)

			continue
		}

		t := &treeBlock{data: b, at: []int64{off}}
		known[string(b[:headerSize])] = t
		blocks = append(blocks, t)
	}

	return blocks
}

// poke changes a few bytes of p, as a number of 1, 2, 4 or 8 bytes, and says how.
func poke(rng *rand.Rand, p []byte) string {
	for {
		n := min(1<<rng.IntN(4), len(p))
		at := rng.IntN(len(p) - n + 1)
		old := bytes.Clone(p[at : at+n])

		pokeAt(rng, p[at:at+n])

		if !bytes.Equal(old, p[at:at+n]) {
			return fmt.Sprintf("byte %d: %x to %x", at, old, p[at:at+n])
		}
	}
}

func pokeAt(rng *rand.Rand, p []byte) {
	n := len(p)
	var v [8]byte

	copy(v[:], p)

	num := binary.LittleEndian.Uint64(v[:])

	switch rng.IntN(6) {
	case 0: // 0
	case 1:
		num = ^uint64(0)
	case 2:
		num = 1 << rng.IntN(8*n)
	case 3:
		num ^= 1 << rng.IntN(8*n)
	case 4:
		num += uint64(rng.IntN(33)) - 16
	case 5:
		num = rng.Uint64()
	}

	if rng.IntN(6) == 0 {
		num = 0
	}

	binary.LittleEndian.PutUint64(v[:], num)
	copy(p, v[:n])
}

// spoilBlock makes one thing of a block wrong, and says what.
func spoilBlock(rng *rand.Rand, b []byte) string {
	owner, level := binary.LittleEndian.Uint64(b[88:]), b[100]
	n := int(binary.LittleEndian.Uint32(b[96:]))
	what := fmt.Sprintf("tree %d level %d, ", int64(owner), level)

	if n == 0 || rng.IntN(20) == 0 {
		return what + "header " + poke(rng, b[80:headerSize])
	}

	i := rng.IntN(n)

	if level > 0 {
		const size = 33 // struct btrfs_key_ptr

		return what + fmt.Sprintf("pointer %d ", i) + poke(rng, b[headerSize+i*size:][:size])
	}

	item := b[headerSize+i*itemSize:][:itemSize]
	what += fmt.Sprintf("item %d (%x,%x,%x) ", i, binary.LittleEndian.Uint64(item), item[8], binary.LittleEndian.Uint64(item[9:]))
	size := binary.LittleEndian.Uint32(item[21:])

	if size == 0 || rng.IntN(8) == 0 {
		return what + "itself " + poke(rng, item)
	}

	// (the first bytes of an item hold most of what matters)
	data := b[headerSize+binary.LittleEndian.Uint32(item[17:]):][:size]

	if rng.IntN(2) == 0 {
		data = data[:min(size, 80)]
	}

	return what + "data " + poke(rng, data)
}

const ( // trees, and types of items
	rootTree   = 1
	devTree    = 4
	fsTree     = 5
	inodeItem  = 0x01
	xattrItem  = 0x18
	dirItem    = 0x54
	dirIndex   = 0x60
	extentData = 0x6c
	rootItem   = 0x84
)

func keyID(key []byte) uint64 {
	return binary.LittleEndian.Uint64(key)
}
func keyOffset(key []byte) uint64 {
	return binary.LittleEndian.Uint64(key[9:])
}

// craftedDisk is a disk whose metadata is changed before each mount, and goes back to what it was.
type craftedDisk struct {
	*goodDisk
	rng    *rand.Rand
	plain  []byte // the file system as it was
	blocks []*treeBlock
}

func crafted(c *harness.Ctx) {
	files := image.Files{}

	for i := range 24 {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(3000+i), 500+i*i*400)
	}

	v := c.NewVolume(harness.VolumeSpec{ID: "b30", Size: 200 * mib, HostFiles: files})

	somethingOfEverything(c, v)

	kinds := filesOfEachKind(c, v)

	v.Eject()

	d := &craftedDisk{goodDisk: keepGood(c, v), rng: rand.New(rand.NewPCG(c.Seed, 3000))}
	d.plain = d.load()
	d.blocks = treeBlocks(d.plain)

	c.Expect(len(d.blocks) > 10, "B30: only %d metadata blocks found", len(d.blocks))

	d.spoiledBlocks()
	d.unlistedTrees()
	d.lyingExtents(files.Hash())
	d.wrongKinds(kinds)
	d.damagedACL()
	d.failingMounts()
	v.Done()
}

// somethingOfEverything makes a snapshot, a compressed file, a stream, a hole, a hard link and a symlink.
func somethingOfEverything(c *harness.Ctx, v *harness.Volume) {
	c.MustRunPS(fmt.Sprintf(`
$r = '%s:\'
& C:\opt\bin\btrfs.exe subvolume create "${r}sub" | Out-Null
[IO.File]::WriteAllText("${r}sub\in.txt", 'x' * 9000)
& C:\opt\bin\btrfs.exe subvolume snapshot $r "${r}snap" | Out-Null
Set-Content "${r}f.txt:stream" ('s' * 5000)
New-Item -ItemType HardLink "${r}hard" -Target "${r}f.txt" | Out-Null
cmd /c mklink "${r}soft" f.txt | Out-Null
icacls $r /grant '*S-1-5-32-545:(OI)(CI)RX' | Out-Null
New-Item -ItemType Directory "${r}c" | Out-Null; & C:\opt\bin\btrfs.exe property set "${r}c" compression zstd | Out-Null
[IO.File]::WriteAllText("${r}c\c.txt", 'compress me ' * 30000)
fsutil file createnew "${r}prealloc" 3000000 | Out-Null
Write-VolumeCache %[1]s`, v.Letter), 2*time.Minute)
}

// write puts metadata into the file system, encrypted if that is.
func (d *craftedDisk) write(off int64, b []byte) {
	if d.v.Container != nil {
		d.c.Must(d.v.Container.EncryptRegion(off, b), "writing to the disk")

		return
	}

	d.c.Must(image.WriteAt(d.v.Image, d.offset+off, b), "writing to the disk")
}

// put signs a block and writes all of its copies.
func (d *craftedDisk) put(t *treeBlock, b []byte) {
	sign(b)

	for _, at := range t.at {
		d.write(at, b)
	}
}

// trees returns the blocks by their tree, without those that no tree refers to any more (they would teach nothing).
func (d *craftedDisk) trees() map[uint64][]*treeBlock {
	owner := func(b *treeBlock) uint64 { return binary.LittleEndian.Uint64(b.data[88:]) }
	generation := func(b *treeBlock) uint64 { return binary.LittleEndian.Uint64(b.data[80:]) }
	newest := map[uint64]uint64{}

	for _, b := range d.blocks {
		newest[owner(b)] = max(newest[owner(b)], generation(b))
	}

	trees := map[uint64][]*treeBlock{}

	for _, b := range d.blocks {
		if generation(b) == newest[owner(b)] {
			trees[owner(b)] = append(trees[owner(b)], b)
		}
	}

	return trees
}

// edit starts from the good disk and has f change items (key and data) in a tree's leaves.
func (d *craftedDisk) edit(tree uint64, f func(key, data []byte) bool) {
	d.restore()

	changed := false

	for _, t := range d.blocks { // (a tree's leaves are of several generations)
		if binary.LittleEndian.Uint64(t.data[88:]) != tree || t.data[100] != 0 {
			continue
		}

		b := bytes.Clone(t.data)

		for i := range int(binary.LittleEndian.Uint32(b[96:])) {
			item := b[headerSize+i*itemSize:][:itemSize]
			at, size := binary.LittleEndian.Uint32(item[17:]), binary.LittleEndian.Uint32(item[21:])

			if f(item[:17], b[headerSize+at:][:size]) {
				changed = true
			}
		}

		d.put(t, b)
	}

	d.c.Expect(changed, "B30: nothing was changed")
}

// spoiledBlocks makes something wrong in up to three blocks, of any trees, or in the superblock, and uses the volume.
func (d *craftedDisk) spoiledBlocks() {
	const rounds = 40
	c, v, rng := d.c, d.v, d.rng
	trees := d.trees() // (by tree, as most blocks are of a few of them)
	owners := slices.Sorted(maps.Keys(trees))
	mounted := 0

	for round := 1; round <= rounds; round++ {
		d.restore()

		var what []string

		if round%8 == 0 {
			what = append(what, d.spoilSuperblock(round%16 == 0))
		} else {
			for range 1 + rng.IntN(3) {
				of := trees[owners[rng.IntN(len(owners))]]
				t := of[rng.IntN(len(of))]
				b := bytes.Clone(t.data)
				what = append(what, spoilBlock(rng, b))

				d.put(t, b)
			}
		}

		c.Logf("B30 round %d: %s", round, strings.Join(what, "; "))
		v.Insert()

		out := c.RunPS(fmt.Sprintf(`
$r = '%s:\'
$n = 0; $bad = 0
foreach ($f in Get-ChildItem $r -Recurse -Force -File -ErrorAction SilentlyContinue) {
    try { [void][IO.File]::ReadAllBytes($f.FullName); $n++ } catch { $bad++ }
    [void](Get-Acl $f.FullName -ErrorAction SilentlyContinue)
}
"READ $n BAD $bad"
try { [IO.File]::WriteAllBytes("${r}dir1\new.bin", (New-Object byte[] 300000)) } catch { }
try { [IO.File]::WriteAllText("${r}dir0\f00.bin", 'changed') } catch { }
try { [IO.File]::AppendAllText("${r}c\c.txt", 'more') } catch { }
Rename-Item "${r}dir2" dir2b -ErrorAction SilentlyContinue
Remove-Item "${r}dir3" -Recurse -Force -ErrorAction SilentlyContinue
& C:\opt\bin\btrfs.exe subvolume delete "${r}snap" 2>&1 | Out-Null
Write-VolumeCache %[1]s -ErrorAction SilentlyContinue`, v.Letter), 3*time.Minute)

		if !strings.Contains(out.Stdout, "READ 0 ") {
			mounted++
		}

		c.Expect(strings.Contains(out.Stdout, "READ "), "B30 round %d: the files weren't gone through: %s\n%s", round, out.Stdout, out.Stderr)
		v.Eject()
	}

	c.Logf("B30: %d of %d damaged volumes could be read", mounted, rounds)
	c.Expect(mounted > 0, "B30: none of the damaged volumes could be read")
}

// spoilSuperblock makes one thing of the superblock wrong, of what follows its checksum, UUID and address, or of the
// system chunks in it, and says what.
func (d *craftedDisk) spoilSuperblock(chunks bool) string {
	sb := bytes.Clone(d.plain[superblockAt:][:4096])
	part := sb[0x48:0xc8]

	if chunks {
		part = sb[0x32b:][:min(0x800, binary.LittleEndian.Uint32(sb[0xa0:]))]
	}

	what := "superblock " + poke(d.rng, part)

	for _, at := range []int64{superblockAt, superblock2} {
		binary.LittleEndian.PutUint64(sb[0x30:], uint64(at))
		sign(sb)
		d.write(at, sb)
	}

	return what
}

// unlistedTrees: one of the trees that every volume has isn't listed: its ROOT_ITEM is an item of an unknown type.
func (d *craftedDisk) unlistedTrees() {
	for _, tree := range []uint64{2, devTree, fsTree, 7} {
		d.edit(rootTree, func(key, _ []byte) bool {
			if keyID(key) != tree || key[8] != rootItem {
				return false
			}

			key[8]++

			return true
		})

		d.c.Logf("B30: without tree %d", tree)
		d.v.Insert()
		d.c.RunPS(fmt.Sprintf(`Get-ChildItem %s:\ -Recurse -Force -ErrorAction SilentlyContinue | ForEach-Object { try { [void][IO.File]::ReadAllBytes($_.FullName) } catch { } }
[IO.File]::WriteAllBytes('%[1]s:\new.bin', (New-Object byte[] 300000)); Write-VolumeCache %[1]s`, d.v.Letter), 3*time.Minute)

		d.v.Eject()
	}
}

// lie is an extent that claims what isn't there.
type lie struct {
	what   string
	which  func(extent []byte) bool
	at     uint64 // the extent's place in its file
	size   uint64 // the file's; 0: as it was
	change func(key, extent []byte)
}

func lies() []lie {
	put := func(b []byte, n uint64) { binary.LittleEndian.PutUint64(b, n) }
	inline := func(e []byte) bool { return e[20] == 0 }
	regular := func(e []byte) bool { return e[20] == 1 && e[16] == 0 && binary.LittleEndian.Uint64(e[21:]) != 0 }

	return []lie{
		{"inline data longer than its item", inline, 0, 1 << 20, func(_, e []byte) { put(e[8:], 1<<20) }},
		{"compressed inline data of 4 GiB", inline, 0, 1 << 20, func(_, e []byte) { put(e[8:], 1<<32-1); e[16] = 1 }},
		{"an extent of 16 TiB", regular, 0, 1 << 30, func(_, e []byte) { put(e[29:], 1<<44); put(e[45:], 1<<44); put(e[8:], 1<<44) }},
		{"more of an extent than there is", regular, 0, 1 << 30, func(_, e []byte) { put(e[45:], 1<<30) }},
		{"a compressed extent of 1 GiB", regular, 0, 1 << 30, func(_, e []byte) { put(e[8:], 1<<30); put(e[45:], 1<<30); e[16] = 3 }},
		{"extents that overlap", func(e []byte) bool { return e[16] != 0 }, 0x20000, 0, func(key, _ []byte) { put(key[9:], 0x1000) }},
		{"a file of a negative size", regular, 0, 1 << 63, func(_, _ []byte) {}},
	}
}

// lyingExtents: a file whose extents claim what isn't there gives an error, not what is in memory behind them; the
// others can be read.
func (d *craftedDisk) lyingExtents(files image.Tree) {
	c, v := d.c, d.v
	all := image.MergeTrees(files, image.Tree{"c/c.txt": image.HashBytes([]byte(strings.Repeat("compress me ", 30000)))})

	for _, k := range lies() {
		var inode uint64

		d.edit(fsTree, func(key, data []byte) bool {
			if inode != 0 || key[8] != extentData || keyOffset(key) != k.at || !k.which(data) {
				return false
			}

			inode = keyID(key)

			return true
		})

		d.edit(fsTree, func(key, data []byte) bool {
			switch {
			case keyID(key) != inode:
				return false
			case key[8] == inodeItem && k.size != 0:
				binary.LittleEndian.PutUint64(data[16:], k.size)

				return true
			case key[8] == extentData && keyOffset(key) == k.at:
				k.change(key, data)

				return true
			}

			return false
		})

		v.Insert()

		got := hashes(c, v.Letter, all)
		wrong := differences(all, got, true)

		c.Expect(len(wrong) == 0, "B30: %s: %s", k.what, strings.Join(wrong, "; "))

		bad := differences(all, got, false)

		c.Logf("B30: %s: %d files give an error", k.what, len(bad))
		c.Expect(len(bad) == 1, "B30: %s: %d files give an error, not one: %s", k.what, len(bad), strings.Join(bad, "; "))
		v.Eject()
	}
}

// wrongKinds: a folder's entries say its files are something else: the inode knows better, and a new name is right again.
func (d *craftedDisk) wrongKinds(kinds string) {
	wrong := map[string]byte{"file": 2, "dir": 1, "chr": 7, "blk": 2, "fifo": 1, "sock": 2, "sym": 3}

	d.edit(fsTree, func(key, data []byte) bool {
		if (key[8] != dirItem && key[8] != dirIndex) || len(data) < 30 || wrong[string(data[30:])] == 0 {
			return false
		}

		data[29] = wrong[string(data[30:])]

		return true
	})

	d.v.Insert()
	btrtest(d.c, "byid", kinds)
	d.v.CheckOut()
}

// damagedACL spoils the root folder's ACL, which every access check of what inherits from it reads: with others in it,
// or cut short.
func (d *craftedDisk) damagedACL() {
	const rootInode, name = 256, "security.NTACL"
	c, v, rng := d.c, d.v, d.rng

	for round := 1; round <= 12; round++ {
		var how string

		d.edit(fsTree, func(key, data []byte) bool {
			if keyID(key) != rootInode || key[8] != xattrItem || len(data) < 30+len(name) || string(data[30:][:len(name)]) != name {
				return false
			}

			acl := data[30+len(name):]

			if round%4 == 0 { // (a header alone, or a piece of it, with zeros after it)
				n := rng.IntN(len(acl))

				clear(acl[n:])

				how = fmt.Sprintf("zeros from byte %d on", n)

				return true
			}

			how = poke(rng, acl[:20]) // struct SECURITY_DESCRIPTOR_RELATIVE: the flags and where the rest is

			if round%2 == 0 {
				how += ", " + poke(rng, acl)
			}

			return true
		})

		c.Logf("B30: the root's ACL, %s", how)
		v.Insert()

		out := c.RunPS(fmt.Sprintf(`$r = '%s:\'
foreach ($p in $r, "${r}dir0", "${r}dir0\f00.bin") { [void](Get-Acl $p -ErrorAction SilentlyContinue) }
try { [IO.File]::WriteAllText("${r}inherits.txt", 'x') } catch { }
mkdir "${r}inherits" -ErrorAction SilentlyContinue | Out-Null
icacls $r /grant '*S-1-5-32-545:(OI)(CI)F' 2>&1 | Out-Null
icacls $r /setowner '*S-1-5-32-544' 2>&1 | Out-Null
"DONE"`, v.Letter), 3*time.Minute)

		c.Expect(strings.Contains(out.Stdout, "DONE"), "B30: with a damaged ACL (%s): %s\n%s", how, out.Stdout, out.Stderr)
		v.Eject()
	}
}

// failingMounts: a volume whose mount fails late is tried again and again: that must cost no memory.
func (d *craftedDisk) failingMounts() {
	c, v := d.c, d.v

	d.restore()

	for _, t := range d.trees()[devTree] {
		for _, at := range t.at {
			d.write(at, make([]byte, nodeSize))
		}
	}

	v.Insert()

	out := c.RunPS(fmt.Sprintf("%s %s 100 open_root 2>&1 | Out-String -Width 400", c.Tool("pool.exe"), v.Path("pool")), 20*time.Minute).Stdout

	c.Expect(strings.Contains(out, "POOL_DONE") && !strings.Contains(out, "LEAK"), "B30: a volume that can't be mounted, tried again and again: %s", out)
	v.Eject()
}
