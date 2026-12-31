// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B60",
		Name:    "btrfs-few-disks",
		OnlyEnc: "none",
		Run:     testFewDisks,
		Title: "RAID0, RAID10, RAID5 and RAID6 on the fewest disks that Linux allows: bad sectors and failing disks do no harm, " +
			"and the volume can be filled beyond the chunks that Linux made",
	})
}

// fewest contains the profiles that Linux allows on fewer disks than one would expect.
var fewest = []raid{
	{profile: "raid0", disks: 1},
	{profile: "raid10", disks: 2, faulty: 1},
	{profile: "raid5", disks: 2, faulty: 1},
	{profile: "raid6", disks: 3, faulty: 2},
}

func testFewDisks(c *harness.Ctx) {
	rng := rand.New(rand.NewPCG(c.Seed, 6000))

	for _, r := range fewest {
		b := newSectorTest(c, "B60", r, rng)

		if r.faulty > 0 {
			b.checkRound("read")
		}

		b.addChunks()

		if r.faulty > 0 {
			b.checkRound("written to")
		}

		b.checkOnHost()
		b.finish()
	}
}

// addChunks writes files until there have to be more chunks for them.
func (b *sectorTest) addChunks() {
	before := len(b.readChunks())

	for i := range 5 {
		file := image.Files{fmt.Sprintf("fill%d.bin", i): pattern.Bytes(b.c.Seed, 6010+uint64(i), 40*mib)}

		putFiles(b.c, b.letter, file, "")

		for name, hash := range file.Hash() {
			b.want[name] = hash
		}
	}

	b.remount()
	b.checkFiles(b.want, "with more files")

	chunks := b.readChunks()

	b.c.Expect(len(chunks) > before, "B60 %s: still only %d chunks", b.profile, before)

	for _, chunk := range chunks {
		b.c.Expect(strings.HasSuffix(strings.ToLower(chunk.Kind), "|"+b.profile) && len(chunk.Stripes) == len(b.disks),
			"B60 %s: a chunk is %s on %d disks", b.profile, chunk.Kind, len(chunk.Stripes))
	}

	b.c.Logf("B60 %s: %d chunks, then %d", b.profile, before, len(chunks))
}

// checkOnHost runs btrfs check, which only finds one disk, so this is only for RAID0.
func (b *sectorTest) checkOnHost() {
	if len(b.disks) > 1 {
		return
	}

	img := b.copyMedium(0)

	defer os.Remove(img)

	checkHostFiles(b.c, img, b.want, b.profile)
}
