// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"maps"
	"math/rand/v2"
	"os"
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

const (
	headerSize = 101 // struct btrfs_header
	itemSize   = 25  // struct btrfs_item
)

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

func crc32c(p []byte) uint32 { return crc32.Checksum(p, crc32.MakeTable(crc32.Castagnoli)) }

func sign(b []byte) { binary.LittleEndian.PutUint32(b, crc32c(b[32:])) }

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

func crafted(c *harness.Ctx) {
	rng := rand.New(rand.NewPCG(c.Seed, 3000))
	files := image.Files{}
	for i := 0; i < 24; i++ {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(3000+i), 500+i*i*400)
	}
	v := c.NewVolume(harness.VolumeSpec{ID: "b30", Size: 200 * mib, HostFiles: files})
	// something of everything: a snapshot, a compressed file, a stream, a hole, a hard link, a symlink
	c.MustPS(fmt.Sprintf(`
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
	kinds := filesOfEachKind(c, v)
	v.Unmount()
	v.Unplug()
	base := fsOffset(c, v)
	plain := v.PlainImage()
	good, err := os.ReadFile(plain)
	c.Must(err, "reading the file system")
	_ = os.Remove(plain)
	keep := c.Path("b30_good.img")
	defer os.Remove(keep)
	c.Must(image.CopyRegion(v.Image, 0, keep, 0, fileSize(c, v.Image), true), "keeping a copy")
	blocks := treeBlocks(good)
	c.Expect(len(blocks) > 10, "B30: only %d metadata blocks found", len(blocks))
	// by tree, as most blocks are of a few of them; what no tree refers to any more would teach nothing
	newest := map[uint64]uint64{}
	for _, b := range blocks {
		owner := binary.LittleEndian.Uint64(b.data[88:])
		newest[owner] = max(newest[owner], binary.LittleEndian.Uint64(b.data[80:]))
	}
	trees := map[uint64][]*treeBlock{}
	for _, b := range blocks {
		if owner := binary.LittleEndian.Uint64(b.data[88:]); binary.LittleEndian.Uint64(b.data[80:]) == newest[owner] {
			trees[owner] = append(trees[owner], b)
		}
	}
	owners := slices.Sorted(maps.Keys(trees))

	write := func(off int64, b []byte) {
		if v.Container != nil {
			c.Must(v.Container.EncryptRegion(off, b), "writing to the disk")
			return
		}
		c.Must(image.WriteAt(v.Image, base+off, b), "writing to the disk")
	}
	mounted := 0
	const rounds = 40
	for round := 1; round <= rounds; round++ {
		c.Must(image.CopyRegion(keep, 0, v.Image, 0, fileSize(c, keep), true), "restoring the disk")
		var what []string
		if round%8 == 0 { // the superblock: what follows its checksum, UUID and address
			sb := bytes.Clone(good[0x10000:0x11000])
			part := sb[0x48:0xc8]
			if round%16 == 0 {
				part = sb[0x32b:][:min(0x800, binary.LittleEndian.Uint32(sb[0xa0:]))] // the system chunks
			}
			what = append(what, "superblock "+poke(rng, part))
			sign(sb)
			for _, at := range []int64{0x10000, 0x4000000} {
				b := bytes.Clone(sb)
				binary.LittleEndian.PutUint64(b[0x30:], uint64(at))
				sign(b)
				write(at, b)
			}
		} else {
			for range 1 + rng.IntN(3) {
				of := trees[owners[rng.IntN(len(owners))]]
				t := of[rng.IntN(len(of))]
				b := bytes.Clone(t.data)
				what = append(what, spoilBlock(rng, b))
				sign(b)
				for _, at := range t.at {
					write(at, b)
				}
			}
		}
		c.Logf("B30 round %d: %s", round, strings.Join(what, "; "))
		v.Plug()
		v.Mount()
		out := c.PS(fmt.Sprintf(`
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
		if out.Code == 0 && !strings.Contains(out.Stdout, "READ 0 ") {
			mounted++
		}
		c.Expect(strings.Contains(out.Stdout, "READ "), "B30 round %d: the files weren't gone through: %s\n%s", round, out.Stdout, out.Stderr)
		v.Unmount()
		v.Unplug()
	}
	c.Logf("B30: %d of %d damaged volumes could be read", mounted, rounds)

	// edit starts from the good disk and has f change items (key and data) in a tree's leaves
	edit := func(tree uint64, f func(key, data []byte) bool) {
		c.Must(image.CopyRegion(keep, 0, v.Image, 0, fileSize(c, keep), true), "restoring the disk")
		changed := false
		for _, t := range blocks { // (a tree's leaves are of several generations)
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
			sign(b)
			for _, at := range t.at {
				write(at, b)
			}
		}
		c.Expect(changed, "B30: nothing was changed")
	}

	// one of the trees that every volume has isn't listed: its ROOT_ITEM is an item of an unknown type
	const rootTree, fsTree, rootItem, inodeItem, extentData = 1, 5, 0x84, 1, 0x6c
	for _, tree := range []uint64{2, 4, 5, 7} {
		edit(rootTree, func(key, _ []byte) bool {
			if binary.LittleEndian.Uint64(key) != tree || key[8] != rootItem {
				return false
			}
			key[8]++
			return true
		})
		c.Logf("B30: without tree %d", tree)
		v.Plug()
		v.Mount()
		c.PS(fmt.Sprintf(`Get-ChildItem %s:\ -Recurse -Force -ErrorAction SilentlyContinue | ForEach-Object { try { [void][IO.File]::ReadAllBytes($_.FullName) } catch { } }
[IO.File]::WriteAllBytes('%[1]s:\new.bin', (New-Object byte[] 300000)); Write-VolumeCache %[1]s`, v.Letter), 3*time.Minute)
		v.Unmount()
		v.Unplug()
	}

	// a file whose extents claim what isn't there gives an error, not what is in memory behind them; the others can be read
	put := func(b []byte, n uint64) { binary.LittleEndian.PutUint64(b, n) }
	inline := func(e []byte) bool { return e[20] == 0 }
	regular := func(e []byte) bool { return e[20] == 1 && e[16] == 0 && binary.LittleEndian.Uint64(e[21:]) != 0 }
	for _, k := range []struct {
		what   string
		which  func(extent []byte) bool
		at     uint64 // the extent's place in its file
		size   uint64 // the file's; 0: as it was
		change func(key, extent []byte)
	}{
		{"inline data longer than its item", inline, 0, 1 << 20, func(_, e []byte) { put(e[8:], 1<<20) }},
		{"compressed inline data of 4 GiB", inline, 0, 1 << 20, func(_, e []byte) { put(e[8:], 1<<32-1); e[16] = 1 }},
		{"an extent of 16 TiB", regular, 0, 1 << 30, func(_, e []byte) { put(e[29:], 1<<44); put(e[45:], 1<<44); put(e[8:], 1<<44) }},
		{"more of an extent than there is", regular, 0, 1 << 30, func(_, e []byte) { put(e[45:], 1<<30) }},
		{"a compressed extent of 1 GiB", regular, 0, 1 << 30, func(_, e []byte) { put(e[8:], 1<<30); put(e[45:], 1<<30); e[16] = 3 }},
		{"extents that overlap", func(e []byte) bool { return e[16] != 0 }, 0x20000, 0, func(key, _ []byte) { put(key[9:], 0x1000) }},
		{"a file of a negative size", regular, 0, 1 << 63, func(_, _ []byte) {}},
	} {
		var inode uint64
		edit(fsTree, func(key, data []byte) bool {
			if inode != 0 || key[8] != extentData || binary.LittleEndian.Uint64(key[9:]) != k.at || !k.which(data) {
				return false
			}
			inode = binary.LittleEndian.Uint64(key)
			return true
		})
		edit(fsTree, func(key, data []byte) bool {
			switch {
			case binary.LittleEndian.Uint64(key) != inode:
				return false
			case key[8] == inodeItem && k.size != 0:
				put(data[16:], k.size)
				return true
			case key[8] == extentData && binary.LittleEndian.Uint64(key[9:]) == k.at:
				k.change(key, data)
				return true
			}
			return false
		})
		v.Plug()
		v.Mount()
		bad := 0
		all := files.Tree()
		all["c/c.txt"] = image.Files{"c.txt": []byte(strings.Repeat("compress me ", 30000))}.Tree()["c.txt"]
		for n, h := range read(c, v, all) {
			if h == "ERROR" {
				bad++
				continue
			}
			c.Expect(h == all[n], "B30: %s: %s reads as %s", k.what, n, h)
		}
		c.Logf("B30: %s: %d files give an error", k.what, bad)
		c.Expect(bad == 1, "B30: %s: %d files give an error, not one", k.what, bad)
		v.Unmount()
		v.Unplug()
	}

	// a folder's entries that say its files are something else: the inode knows better, and a new name is right again
	const dirItem, dirIndex = 0x54, 0x60
	wrong := map[string]byte{"file": 2, "dir": 1, "chr": 7, "blk": 2, "fifo": 1, "sock": 2, "sym": 3}
	edit(fsTree, func(key, data []byte) bool {
		if (key[8] != dirItem && key[8] != dirIndex) || len(data) < 30 || wrong[string(data[30:])] == 0 {
			return false
		}
		data[29] = wrong[string(data[30:])]
		return true
	})
	v.Plug()
	v.Mount()
	btrtest(c, "byid", kinds)
	v.CheckOut()

	// the root folder's ACL, which every access check of what inherits from it reads: with others in it, or cut short
	const rootInode, xattrItem = 256, 0x18
	for round := 1; round <= 12; round++ {
		var how string
		edit(fsTree, func(key, data []byte) bool {
			const name = "security.NTACL"
			if binary.LittleEndian.Uint64(key) != rootInode || key[8] != xattrItem || len(data) < 30+len(name) || string(data[30:][:len(name)]) != name {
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
		v.Plug()
		v.Mount()
		out := c.PS(fmt.Sprintf(`$r = '%s:\'
foreach ($p in $r, "${r}dir0", "${r}dir0\f00.bin") { [void](Get-Acl $p -ErrorAction SilentlyContinue) }
try { [IO.File]::WriteAllText("${r}inherits.txt", 'x') } catch { }
mkdir "${r}inherits" -ErrorAction SilentlyContinue | Out-Null
icacls $r /grant '*S-1-5-32-545:(OI)(CI)F' 2>&1 | Out-Null
icacls $r /setowner '*S-1-5-32-544' 2>&1 | Out-Null
"DONE"`, v.Letter), 3*time.Minute)
		c.Expect(strings.Contains(out.Stdout, "DONE"), "B30: with a damaged ACL (%s): %s\n%s", how, out.Stdout, out.Stderr)
		v.Unmount()
		v.Unplug()
	}

	// a volume whose mount fails late, tried again and again: that must cost no memory
	const devTree = 4
	c.Must(image.CopyRegion(keep, 0, v.Image, 0, fileSize(c, keep), true), "restoring the disk")
	for _, t := range trees[devTree] {
		for _, at := range t.at {
			write(at, make([]byte, nodeSize))
		}
	}
	v.Plug()
	v.Mount()
	out := c.PS(fmt.Sprintf("%s %s 100 open_root 2>&1 | Out-String -Width 400", c.Tool("pool.exe"), v.Path("pool")), 20*time.Minute).Stdout
	c.Expect(strings.Contains(out, "POOL_DONE") && !strings.Contains(out, "LEAK"), "B30: a volume that can't be mounted, tried again and again: %s", out)
	v.Unmount()
	v.Unplug()
	v.Done()
}
