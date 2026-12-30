// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F51",
		Name: "bad-places",
		Run:  testBadPlaces,
		SkipOn: func(_ string, encrypted bool) string {
			if encrypted {
				return "looks for the file's data on the disk"
			}

			return ""
		},
		Title: "three places of a file, 32 KiB each, can't be written: forcing the file to the disk fails, but everything around " +
			"these places is on the disk",
	})
}

const page = 4096

func testBadPlaces(c *harness.Ctx) {
	const (
		size = 16 * MiB
		bad  = 32 << 10
	)

	v := c.NewVolume(harness.VolumeSpec{ID: "f51", Size: 512 * MiB, NVMe: true})
	before, after := pattern.Bytes(c.Seed, 1, size), pattern.Bytes(c.Seed, 2, size)

	c.MustRunPS(fmt.Sprintf(`[void][IO.Directory]::CreateDirectory('%s')`, v.Path("place")), time.Minute)

	if c.FS.Name() == "btrfs" {
		// so that the file is overwritten in place, as it is with the others
		rc, out := c.Run(c.Tool("btrtest.exe")+" nocow "+v.Path("place"), time.Minute)

		c.Expect(rc == 0, "F51: btrtest nocow: exit code %d:\n%s", rc, out)
	}

	for name, data := range map[string][]byte{"before.bin": before, "after.bin": after} {
		local := c.Path(name)

		c.Must(os.WriteFile(local, data, 0o644), "writing %s", name)
		c.Push(local)
	}

	c.MustRunPS(fmt.Sprintf(`Copy-Item '%s' '%s'`, c.Tool("before.bin"), v.Path("place/data.bin")), time.Minute)
	v.Eject()

	places := findPages(c, v.Image, before)
	ranges := []nbdcache.Range{}
	unwritable := map[int]bool{}

	for _, at := range []int{size / 5, size / 2, size - MiB} {
		first := at / page

		for i := first; i < first+bad/page; i++ {
			c.Expect(places[i] >= 0, "F51: page %d of the file isn't on the disk", i)

			ranges = append(ranges, nbdcache.Range{Start: places[i], End: places[i] + page})
			unwritable[i] = true
		}
	}

	v.Cache = c.CacheDisk("f51", v.Image, page)
	v.Insert()
	v.Cache.FailWrites(ranges...)

	out := strings.TrimSpace(c.RunPS(fmt.Sprintf(recoveredScript, v.Path("place/data.bin"), c.Tool("after.bin")), 5*time.Minute).Stdout)

	v.Eject()
	v.Cache.Stop()
	v.Cache = nil

	img, err := os.Open(v.Image)

	c.Must(err, "opening the image")

	defer img.Close()

	var lost []int

	for i, at := range places {
		got := make([]byte, page)
		_, err := img.ReadAt(got, at)

		c.Must(err, "reading the image")

		if !unwritable[i] && !bytes.Equal(got, after[i*page:(i+1)*page]) {
			lost = append(lost, i)
		}
	}

	c.Logf("F51: %s; %d of %d good pages weren't written", out, len(lost), len(places)-len(unwritable))
	c.Expect(!strings.HasPrefix(out, "fine"), "F51: forcing the file to the disk worked although parts of it can't be written")
	c.Expect(len(lost) == 0, "F51: pages that could have been written are lost: %v", lost[:min(len(lost), 40)])

	v.LastCheck()
}

// findPages returns where each page of data is on the disk, or -1.
func findPages(c *harness.Ctx, path string, data []byte) []int64 {
	pages := map[string]int{}

	for i := range len(data) / page {
		pages[string(data[i*page:(i+1)*page])] = i
	}

	found := slices.Repeat([]int64{-1}, len(data)/page)
	img, err := os.ReadFile(path)

	c.Must(err, "reading the image")

	for at := 0; at+page <= len(img); at += page {
		if i, ok := pages[string(img[at:at+page])]; ok {
			found[i] = int64(at)
		}
	}

	return found
}
