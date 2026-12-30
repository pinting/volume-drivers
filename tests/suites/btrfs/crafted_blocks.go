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
)

// treeBlock is a metadata block, along with the location of its copies in the filesystem.
type treeBlock struct {
	data   []byte
	places []int64
}

func (t *treeBlock) getOwner() uint64 {
	return binary.LittleEndian.Uint64(t.data[88:])
}

func (t *treeBlock) getGeneration() uint64 {
	return binary.LittleEndian.Uint64(t.data[80:])
}

// findTreeBlocks finds the metadata blocks that are in use. This can include some left over from
// the last commits.
func findTreeBlocks(fs []byte) []*treeBlock {
	var blocks []*treeBlock

	fsid := fs[superblockAt+0x20:][:16]
	known := map[string]*treeBlock{}

	for off := int64(1 << 20); off+nodeSize <= int64(len(fs)); off += 4096 {
		data := fs[off : off+nodeSize]

		if !bytes.Equal(data[0x20:0x30], fsid) || computeCRC(data[32:]) != binary.LittleEndian.Uint32(data) {
			continue
		}

		header := string(data[:headerSize])

		if known[header] == nil {
			known[header] = &treeBlock{data: data}
			blocks = append(blocks, known[header])
		}

		known[header].places = append(known[header].places, off)
	}

	return blocks
}

// poke changes a few bytes of p, treating them as a number of 1, 2, 4 or 8 bytes, and returns a
// description.
func poke(rng *rand.Rand, p []byte) string {
	for {
		n := min(1<<rng.IntN(4), len(p))
		at := rng.IntN(len(p) - n + 1)
		old := bytes.Clone(p[at : at+n])

		pokeNumber(rng, p[at:at+n])

		if !bytes.Equal(old, p[at:at+n]) {
			return fmt.Sprintf("byte %d: %x to %x", at, old, p[at:at+n])
		}
	}
}

func pokeNumber(rng *rand.Rand, p []byte) {
	var padded [8]byte

	copy(padded[:], p)

	number := binary.LittleEndian.Uint64(padded[:])

	switch rng.IntN(6) {
	case 0: // set it to 0
	case 1:
		number = ^uint64(0)
	case 2:
		number = 1 << rng.IntN(8*len(p))
	case 3:
		number ^= 1 << rng.IntN(8*len(p))
	case 4:
		number += uint64(rng.IntN(33)) - 16
	case 5:
		number = rng.Uint64()
	}

	if rng.IntN(6) == 0 {
		number = 0
	}

	binary.LittleEndian.PutUint64(padded[:], number)
	copy(p, padded[:])
}

// spoilBlock changes one thing in a block to something invalid, and returns a description.
func spoilBlock(rng *rand.Rand, block []byte) string {
	owner, level := binary.LittleEndian.Uint64(block[88:]), block[100]
	count := int(binary.LittleEndian.Uint32(block[96:]))
	what := fmt.Sprintf("tree %d level %d, ", int64(owner), level)

	if count == 0 || rng.IntN(20) == 0 {
		return what + "header " + poke(rng, block[80:headerSize])
	}

	i := rng.IntN(count)

	if level > 0 {
		const size = 33 // struct btrfs_key_ptr

		return what + fmt.Sprintf("pointer %d ", i) + poke(rng, block[headerSize+i*size:][:size])
	}

	return what + fmt.Sprintf("item %d ", i) + spoilItem(rng, block, block[headerSize+i*itemSize:][:itemSize])
}

func spoilItem(rng *rand.Rand, block, item []byte) string {
	offset, size := binary.LittleEndian.Uint32(item[17:]), binary.LittleEndian.Uint32(item[21:])
	what := fmt.Sprintf("(%x,%x,%x) ", getKeyID(item), item[8], getKeyOffset(item))

	if size == 0 || rng.IntN(8) == 0 {
		return what + "itself " + poke(rng, item)
	}

	// most of what matters is in the first bytes of an item
	data := block[headerSize+offset:][:size]

	if rng.IntN(2) == 0 {
		data = data[:min(size, 80)]
	}

	return what + "data " + poke(rng, data)
}

// groupByTree returns the blocks for each tree. It leaves out trees that aren't referred to any
// more, as testing these would be pointless.
func (d *craftedDisk) groupByTree() map[uint64][]*treeBlock {
	newest := map[uint64]uint64{}

	for _, block := range d.blocks {
		newest[block.getOwner()] = max(newest[block.getOwner()], block.getGeneration())
	}

	trees := map[uint64][]*treeBlock{}

	for _, block := range d.blocks {
		if owner := block.getOwner(); block.getGeneration() == newest[owner] {
			trees[owner] = append(trees[owner], block)
		}
	}

	return trees
}

// useSpoiledScript reads, changes and deletes whatever it can.
const useSpoiledScript = `
$r = '{{l}}:\'
$n = 0
$bad = 0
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
& C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe subvolume delete "${r}snap" 2>&1 | Out-Null
try { {{flush}} } catch { }`

// checkSpoiledBlocks corrupts up to three blocks from any trees, or the superblock, and then uses
// the volume.
func (d *craftedDisk) checkSpoiledBlocks() {
	const rounds = 40

	trees := d.groupByTree()
	readable := 0

	for round := 1; round <= rounds; round++ {
		d.restore()

		var what string

		if round%8 == 0 {
			what = d.spoilSuperblock(round%16 == 0)
		} else {
			what = d.spoilBlocks(trees)
		}

		d.c.Logf("B30 round %d: %s", round, what)
		d.v.Insert()

		out := d.c.RunPS(renderPS(useSpoiledScript, d.v.Letter), 3*time.Minute)

		if !strings.Contains(out.Stdout, "READ 0 ") {
			readable++
		}

		d.c.Expect(strings.Contains(out.Stdout, "READ "),
			"B30 round %d: the files weren't gone through: %s\n%s", round, out.Stdout, out.Stderr)

		d.v.Eject()
	}

	d.c.Logf("B30: %d of %d damaged volumes could be read", readable, rounds)
	d.c.Expect(readable > 0, "B30: none of the damaged volumes could be read")
}

// spoilBlocks corrupts up to three blocks and returns a description. It chooses the tree first, as
// most of the blocks belong to just a few trees.
func (d *craftedDisk) spoilBlocks(trees map[uint64][]*treeBlock) string {
	owners := slices.Sorted(maps.Keys(trees))

	var what []string

	for range 1 + d.rng.IntN(3) {
		tree := trees[owners[d.rng.IntN(len(owners))]]
		block := tree[d.rng.IntN(len(tree))]
		spoiled := bytes.Clone(block.data)
		what = append(what, spoilBlock(d.rng, spoiled))

		d.putBlock(block, spoiled)
	}

	return strings.Join(what, "; ")
}

// spoilSuperblock corrupts one thing in the superblock, either in the fields after the checksum,
// UUID and address or in the system chunks, and returns a description.
func (d *craftedDisk) spoilSuperblock(chunks bool) string {
	sb := bytes.Clone(d.plain[superblockAt:][:4096])
	part := sb[0x48:0xc8]

	if chunks {
		part = sb[0x32b:][:min(0x800, binary.LittleEndian.Uint32(sb[0xa0:]))]
	}

	what := "superblock " + poke(d.rng, part)

	for _, at := range []int64{superblockAt, superblock2} {
		binary.LittleEndian.PutUint64(sb[0x30:], uint64(at))
		signBlock(sb)
		d.writeMetadata(at, sb)
	}

	return what
}

const useUnlistedScript = `
Get-ChildItem {{l}}:\ -Recurse -Force -ErrorAction SilentlyContinue |
    ForEach-Object { try { [void][IO.File]::ReadAllBytes($_.FullName) } catch { } }
[IO.File]::WriteAllBytes('{{l}}:\new.bin', (New-Object byte[] 300000))
{{flush}}`

// checkUnlistedTrees removes one of the trees that every volume has from the list, by changing its
// ROOT_ITEM to an unknown type.
func (d *craftedDisk) checkUnlistedTrees() {
	for _, tree := range []uint64{extentTree, devTree, fsTree, csumTree} {
		d.editItems(rootTree, func(key, _ []byte) bool {
			if getKeyID(key) != tree || key[8] != rootItem {
				return false
			}

			key[8]++

			return true
		})

		d.c.Logf("B30: without tree %d", tree)
		d.v.Insert()
		d.c.RunPS(renderPS(useUnlistedScript, d.v.Letter), 3*time.Minute)
		d.v.Eject()
	}
}
