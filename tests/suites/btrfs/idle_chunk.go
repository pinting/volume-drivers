// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B24",
		Name:   "btrfs-new-chunk",
		OnlyFS: "btrfs",
		Run:    newChunk,
		Title: "metadata gets a new chunk while the last chunk on the disk, for data, isn't used: the free space tree still counts what's " +
			"free in that one",
	})
}

// newChunk: a new chunk's entries in the free space tree come right after those of the chunk before, whose last one
// was taken away. That chunk's own update repaired it, unless nothing in it had changed: here it's a data chunk, and
// all files after it are so small that they are in the metadata.
func newChunk(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b24", Size: 900 * mib, NVMe: true})
	chunks := func() (types []string) { // in the order of their addresses
		r, err := hostexec.Run(nil, 0, "btrfs", "inspect-internal", "dump-tree", "-t", "chunk", v.PlainImage())
		c.Must(err, "reading the chunk tree")
		c.Expect(r.Code == 0, "reading the chunk tree: %s", report.Tail(r.Output(), 1000))
		for _, l := range strings.Split(r.Output(), "\n") {
			if _, t, ok := strings.Cut(l, " stripe_len "); ok && strings.Contains(l, "length ") {
				_, t, _ = strings.Cut(t, " type ")
				types = append(types, strings.Split(t, "|")[0])
			}
		}
		return
	}
	c.MustPS(fmt.Sprintf(`$b = New-Object byte[] 1MB; $f = [IO.File]::Create('%[1]s:\data.bin'); for ($i = 0; $i -lt 40; $i++) { $f.Write($b, 0, $b.Length) }; $f.Close()
Write-VolumeCache %[1]s`, v.Letter), 2*time.Minute)
	before := chunks()
	c.Expect(len(before) > 0 && before[len(before)-1] == "DATA", "B24: the last chunk isn't one for data: %v", before)
	const round = 15000
	for i := 0; ; i++ {
		c.Expect(i < 8, "B24: %d files, and no new chunk", i*round)
		c.MustPS(fmt.Sprintf(`$d = '%[1]s:\d%[2]d'; [IO.Directory]::CreateDirectory($d) | Out-Null; $s = 'x' * 2000
for ($i = 0; $i -lt %[3]d; $i++) { [IO.File]::WriteAllText("$d\f$i", $s) }
Write-VolumeCache %[1]s`, v.Letter, i, round), 10*time.Minute)
		if now := chunks(); len(now) > len(before) {
			c.Logf("B24: chunks %v after %d files, %v before", now, (i+1)*round, before)
			c.Expect(now[len(before)] == "METADATA", "B24: the new chunk isn't one for metadata")
			break
		}
	}
	v.Finish()
}
