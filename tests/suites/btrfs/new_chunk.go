// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:   "B24",
		Name: "btrfs-new-chunk",
		Run:  testNewChunk,
		Title: "metadata gets a new chunk while the last chunk on the disk, for data, isn't used: the free space tree still counts what's " +
			"free in that one",
	})
}

const smallFilesScript = `
$d = '{{l}}:\d{{round}}'
[IO.Directory]::CreateDirectory($d) | Out-Null
$s = 'x' * 2000
for ($i = 0; $i -lt {{n}}; $i++) { [IO.File]::WriteAllText("$d\f$i", $s) }
{{flush}}`

// testNewChunk checks a case where the entries of a new chunk in the free space tree come directly
// after those of the previous one, whose last entry has been removed. This got repaired when the
// previous chunk was updated, unless nothing in it had changed. Here this is a data chunk, and all
// files created afterwards are small enough to be stored in the metadata.
func testNewChunk(c *harness.Ctx) {
	const (
		rounds = 8
		files  = 15000 // per round
	)

	v := c.NewVolume(harness.VolumeSpec{ID: "b24", Size: 900 * mib, NVMe: true})

	c.MustRunPS(renderPS(`$b = New-Object byte[] 1MB
$f = [IO.File]::Create('{{l}}:\data.bin')
for ($i = 0; $i -lt 40; $i++) { $f.Write($b, 0, $b.Length) }
$f.Close()
{{flush}}`, v.Letter), 2*time.Minute)

	before := listChunkKinds(c, v)

	c.Expect(len(before) > 0 && before[len(before)-1] == "DATA", "B24: the last chunk isn't one for data: %v", before)

	now := before

	for round := 0; len(now) == len(before); round++ {
		c.Expect(round < rounds, "B24: %d files, and no new chunk", rounds*files)
		c.MustRunPS(renderPS(smallFilesScript, v.Letter, "round", round, "n", files), 10*time.Minute)

		now = listChunkKinds(c, v)
	}

	c.Logf("B24: chunks %v, %v before", now, before)
	c.Expect(now[len(before)] == "METADATA", "B24: the new chunk isn't one for metadata")
	v.Finish()
}

// listChunkKinds returns the types of the chunks in order of address.
func listChunkKinds(c *harness.Ctx, v *harness.Volume) []string {
	img := v.ExtractImage()

	defer os.Remove(img)

	var kinds []string

	for _, chunk := range readChunks(c, img) {
		kind, _, _ := strings.Cut(chunk.Kind, "|")
		kinds = append(kinds, kind)
	}

	return kinds
}
