// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:         "B30",
		Name:       "btrfs-crafted",
		OnlyEnc:    "luks",
		OnlyEncWhy: "the volume may not mount at all, which only WinLUKS' volumes show without failing",
		Run:        testCraftedMetadata,
		Title: "a disk whose metadata is wrong although its checksums are right, as somebody made it: whatever of it is wrong, " +
			"Windows neither crashes nor hangs, and lets go of the disk",
	})
}

// IDs of trees and types of items
const (
	rootTree   = 1
	extentTree = 2
	devTree    = 4
	fsTree     = 5
	csumTree   = 7
	inodeItem  = 0x01
	xattrItem  = 0x18
	dirItem    = 0x54
	dirIndex   = 0x60
	extentData = 0x6c
	rootItem   = 0x84
)

// craftedDisk is a disk for which the metadata is modified before each mount and restored
// afterwards.
type craftedDisk struct {
	*goodDisk
	rng    *rand.Rand
	plain  []byte // the original filesystem
	blocks []*treeBlock
}

func testCraftedMetadata(c *harness.Ctx) {
	files := image.Files{}

	for i := range 24 {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(3000+i), 500+i*i*400)
	}

	v := c.NewVolume(harness.VolumeSpec{ID: "b30", Size: 200 * mib, HostFiles: files})

	c.MustRunPS(renderPS(everyKindScript, v.Letter), 2*time.Minute)

	kinds := makeFilesOfEachKind(c, v)

	v.Eject()

	d := &craftedDisk{goodDisk: keepGood(c, v), rng: rand.New(rand.NewPCG(c.Seed, 3000))}
	d.plain = d.readFS()
	d.blocks = findTreeBlocks(d.plain)

	c.Expect(len(d.blocks) > 10, "B30: only %d metadata blocks found", len(d.blocks))
	d.checkSpoiledBlocks()
	d.checkUnlistedTrees()
	d.checkLyingExtents(files.Hash())
	d.checkWrongKinds(kinds)
	d.checkDamagedACL()
	d.checkFailingMounts()
	v.Done()
}

// everyKindScript creates a snapshot, a compressed file, a stream, a hole, a hard link and a
// symlink.
const everyKindScript = `
$r = '{{l}}:\'
& C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe subvolume create "${r}sub" | Out-Null
[IO.File]::WriteAllText("${r}sub\in.txt", 'x' * 9000)
& C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe subvolume snapshot $r "${r}snap" | Out-Null
Set-Content "${r}f.txt:stream" ('s' * 5000)
New-Item -ItemType HardLink "${r}hard" -Target "${r}f.txt" | Out-Null
cmd /c mklink "${r}soft" f.txt | Out-Null
icacls $r /grant '*S-1-5-32-545:(OI)(CI)RX' | Out-Null
New-Item -ItemType Directory "${r}c" | Out-Null
& C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe property set "${r}c" compression zstd | Out-Null
[IO.File]::WriteAllText("${r}c\c.txt", 'compress me ' * 30000)
fsutil file createnew "${r}prealloc" 3000000 | Out-Null
{{flush}}`

// writeMetadata writes metadata to the filesystem, encrypting it if necessary.
func (d *craftedDisk) writeMetadata(off int64, b []byte) {
	if d.v.Container != nil {
		d.c.Must(d.v.Container.EncryptRegion(off, b), "writing to the disk")

		return
	}

	d.c.Must(image.WriteAt(d.v.Image, d.offset+off, b), "writing to the disk")
}

// putBlock calculates the checksum of a block and writes all of its copies.
func (d *craftedDisk) putBlock(t *treeBlock, b []byte) {
	signBlock(b)

	for _, at := range t.places {
		d.writeMetadata(at, b)
	}
}

// checkFailingMounts checks that a mount that fails at a late stage doesn't leak memory, as Windows
// keeps trying again.
func (d *craftedDisk) checkFailingMounts() {
	d.restore()

	for _, block := range d.groupByTree()[devTree] {
		for _, at := range block.places {
			d.writeMetadata(at, make([]byte, nodeSize))
		}
	}

	d.v.Insert()

	command := fmt.Sprintf("%s %s 100 open_root 2>&1 | Out-String -Width 400", d.c.Tool("pool.exe"), d.v.Path("pool"))
	out := d.c.RunPS(command, 20*time.Minute).Stdout

	d.c.Expect(strings.Contains(out, "POOL_DONE") && !strings.Contains(out, "LEAK"),
		"B30: a volume that can't be mounted, tried again and again: %s", out)

	d.v.Eject()
}
