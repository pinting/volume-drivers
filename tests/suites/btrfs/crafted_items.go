// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
)

func getKeyID(key []byte) uint64 {
	return binary.LittleEndian.Uint64(key)
}

func getKeyOffset(key []byte) uint64 {
	return binary.LittleEndian.Uint64(key[9:])
}

// editItems starts from the good disk and has edit change items (key and data) in a tree's leaves.
func (d *craftedDisk) editItems(tree uint64, edit func(key, data []byte) bool) {
	d.restore()

	changed := false

	for _, block := range d.blocks { // (a tree's leaves are of several generations)
		if block.getOwner() != tree || block.data[100] != 0 {
			continue
		}

		edited := bytes.Clone(block.data)

		for i := range int(binary.LittleEndian.Uint32(edited[96:])) {
			item := edited[headerSize+i*itemSize:][:itemSize]
			at, size := binary.LittleEndian.Uint32(item[17:]), binary.LittleEndian.Uint32(item[21:])

			if edit(item[:17], edited[headerSize+at:][:size]) {
				changed = true
			}
		}

		d.putBlock(block, edited)
	}

	d.c.Expect(changed, "B30: nothing was changed")
}

// lie is an extent that claims what isn't there.
type lie struct {
	what   string
	which  func(extent []byte) bool
	at     uint64 // the extent's place in its file
	size   uint64 // the file's; 0: as it was
	change func(key, extent []byte)
}

// struct btrfs_file_extent_item
const (
	extentRAMBytes    = 8
	extentCompression = 16
	extentType        = 20
	extentAddress     = 21
	extentDiskBytes   = 29
	extentBytes       = 45
)

func isInline(extent []byte) bool {
	return extent[extentType] == 0
}

func isCompressed(extent []byte) bool {
	return extent[extentCompression] != 0
}

func isRegular(extent []byte) bool {
	return extent[extentType] == 1 && !isCompressed(extent) && binary.LittleEndian.Uint64(extent[extentAddress:]) != 0
}

// setNumbers sets the 64-bit numbers at some places of an extent.
func setNumbers(extent []byte, number uint64, places ...int) {
	for _, at := range places {
		binary.LittleEndian.PutUint64(extent[at:], number)
	}
}

var lies = []lie{
	{
		what:  "inline data longer than its item",
		which: isInline,
		size:  1 << 20,
		change: func(_, extent []byte) {
			setNumbers(extent, 1<<20, extentRAMBytes)
		},
	},
	{
		what:  "compressed inline data of 4 GiB",
		which: isInline,
		size:  1 << 20,
		change: func(_, extent []byte) {
			setNumbers(extent, 1<<32-1, extentRAMBytes)

			extent[extentCompression] = 1
		},
	},
	{
		what:  "an extent of 16 TiB",
		which: isRegular,
		size:  1 << 30,
		change: func(_, extent []byte) {
			setNumbers(extent, 1<<44, extentDiskBytes, extentBytes, extentRAMBytes)
		},
	},
	{
		what:  "more of an extent than there is",
		which: isRegular,
		size:  1 << 30,
		change: func(_, extent []byte) {
			setNumbers(extent, 1<<30, extentBytes)
		},
	},
	{
		what:  "a compressed extent of 1 GiB",
		which: isRegular,
		size:  1 << 30,
		change: func(_, extent []byte) {
			setNumbers(extent, 1<<30, extentRAMBytes, extentBytes)

			extent[extentCompression] = 3
		},
	},
	{
		what:  "extents that overlap",
		which: isCompressed,
		at:    0x20000,
		change: func(key, _ []byte) {
			binary.LittleEndian.PutUint64(key[9:], 0x1000)
		},
	},
	{
		what:   "a file of a negative size",
		which:  isRegular,
		size:   1 << 63,
		change: func(_, _ []byte) {},
	},
}

// checkLyingExtents: a file whose extents claim what isn't there gives an error, not what is in memory behind them; the
// others can be read.
func (d *craftedDisk) checkLyingExtents(files image.Tree) {
	compressed := []byte(strings.Repeat("compress me ", 30000))
	all := image.MergeTrees(files, image.Tree{"c/c.txt": image.HashBytes(compressed)})

	for _, l := range lies {
		d.tellLie(l)
		d.v.Insert()

		got := readHashes(d.c, d.v.Letter, all)
		wrong := findDifferences(all, got, true)
		failed := findDifferences(all, got, false)

		d.c.Expect(len(wrong) == 0, "B30: %s: %s", l.what, strings.Join(wrong, "; "))
		d.c.Logf("B30: %s: %d files give an error", l.what, len(failed))
		d.c.Expect(len(failed) == 1,
			"B30: %s: %d files give an error, not one: %s", l.what, len(failed), strings.Join(failed, "; "))

		d.v.Eject()
	}
}

// tellLie has the first extent that it can be told of tell a lie, and the size of its file fit to it.
func (d *craftedDisk) tellLie(l lie) {
	var inode uint64

	d.editItems(fsTree, func(key, data []byte) bool {
		if inode != 0 || key[8] != extentData || getKeyOffset(key) != l.at || !l.which(data) {
			return false
		}

		inode = getKeyID(key)

		return true
	})

	d.editItems(fsTree, func(key, data []byte) bool {
		if getKeyID(key) != inode {
			return false
		}

		if key[8] == inodeItem && l.size != 0 {
			binary.LittleEndian.PutUint64(data[16:], l.size)

			return true
		}

		if key[8] == extentData && getKeyOffset(key) == l.at {
			l.change(key, data)

			return true
		}

		return false
	})
}

// checkWrongKinds: a folder's entries say its files are something else: the inode knows better, and a new name is right
// again.
func (d *craftedDisk) checkWrongKinds(kinds string) {
	wrong := map[string]byte{"file": 2, "dir": 1, "chr": 7, "blk": 2, "fifo": 1, "sock": 2, "sym": 3}

	d.editItems(fsTree, func(key, data []byte) bool {
		if (key[8] != dirItem && key[8] != dirIndex) || len(data) < 30 || wrong[string(data[30:])] == 0 {
			return false
		}

		data[29] = wrong[string(data[30:])]

		return true
	})

	d.v.Insert()
	runTool(d.c, "byid", kinds)
	d.v.CheckOut()
}

const useACLsScript = `
$r = '{{l}}:\'
foreach ($p in $r, "${r}dir0", "${r}dir0\f00.bin") { [void](Get-Acl $p -ErrorAction SilentlyContinue) }
try { [IO.File]::WriteAllText("${r}inherits.txt", 'x') } catch { }
mkdir "${r}inherits" -ErrorAction SilentlyContinue | Out-Null
icacls $r /grant '*S-1-5-32-545:(OI)(CI)F' 2>&1 | Out-Null
icacls $r /setowner '*S-1-5-32-544' 2>&1 | Out-Null
"DONE"`

// checkDamagedACL spoils the root folder's ACL, which every access check of what inherits from it reads: with others in
// it, or cut short.
func (d *craftedDisk) checkDamagedACL() {
	const (
		rootInode = 256
		name      = "security.NTACL"
	)

	for round := 1; round <= 12; round++ {
		var how string

		d.editItems(fsTree, func(key, data []byte) bool {
			if getKeyID(key) != rootInode || key[8] != xattrItem || !bytes.HasPrefix(data[min(30, len(data)):], []byte(name)) {
				return false
			}

			how = spoilACL(d.rng, data[30+len(name):], round)

			return true
		})

		d.c.Logf("B30: the root's ACL, %s", how)
		d.v.Insert()

		out := d.c.RunPS(renderPS(useACLsScript, d.v.Letter), 3*time.Minute)

		d.c.Expect(strings.Contains(out.Stdout, "DONE"),
			"B30: with a damaged ACL (%s): %s\n%s", how, out.Stdout, out.Stderr)

		d.v.Eject()
	}
}

// spoilACL makes something of a security descriptor wrong, another thing each round, and says what.
func spoilACL(rng *rand.Rand, acl []byte, round int) string {
	if round%4 == 0 { // (a header alone, or a piece of it, with zeros after it)
		n := rng.IntN(len(acl))

		clear(acl[n:])

		return fmt.Sprintf("zeros from byte %d on", n)
	}

	how := poke(rng, acl[:20]) // struct SECURITY_DESCRIPTOR_RELATIVE: the flags and where the rest is

	if round%2 == 0 {
		how += ", " + poke(rng, acl)
	}

	return how
}
