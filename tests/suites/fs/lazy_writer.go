// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
)

func init() {
	harness.Register(harness.Test{
		ID:      "F55",
		Name:    "lazy-writer",
		Run:     testLazyWriter,
		OnlyEnc: "none", // this looks for the data on the disk
		Title: "forcing a file to the disk while Windows is writing parts of it by itself, on a healthy disk and after one has refused writes: " +
			"every page is on the disk when the call returns",
	})
}

// Each page begins with the number of the round, so that it differs from the one before. Windows starts
// writing by itself while the file is being filled.
const lazyWriterScript = `
$b = [IO.File]::ReadAllBytes('%s')
$round = [BitConverter]::GetBytes([long]%d)
for ($i = 0; $i -lt $b.Length; $i += 4096) { [Buffer]::BlockCopy($round, 0, $b, $i, 8) }
$f = [IO.File]::Open('%s', 'Open', 'Write', 'ReadWrite')
$result = 'fine'
try {
	for ($i = 0; $i -lt $b.Length; $i += 1MB) { $f.Write($b, $i, 1MB) }
	Start-Sleep -Milliseconds %d
	$f.Flush($true)
} catch { $result = $_.Exception.GetBaseException().GetType().Name }
try { $f.Dispose() } catch { }
$result`

// lazyWriter is a volume with one file, which is written in many rounds.
type lazyWriter struct {
	c     *harness.Ctx
	v     *harness.Volume
	name  string
	data  []byte
	round int
}

func testLazyWriter(c *harness.Ctx) {
	const size = 512 * MiB

	v := c.NewVolume(harness.VolumeSpec{ID: "f55", Size: size, NVMe: true})
	large := &lazyWriter{c: c, v: v, name: "large.bin", data: pattern.Bytes(c.Seed, 5500, 40*MiB)}
	small := &lazyWriter{c: c, v: v, name: "small.bin", data: pattern.Bytes(c.Seed, 5501, 3*MiB)}

	for _, w := range []*lazyWriter{large, small} {
		copyFiles(c, v, image.Files{w.name: make([]byte, len(w.data))})
		c.Must(os.WriteFile(c.Path(w.name), w.data, 0o644), "writing %s", w.name)
		c.Push(c.Path(w.name))
	}

	v.Eject()
	v.Cache = c.CacheDisk("f55", v.Image, 4096)
	v.Insert()

	for i := range 25 {
		result := large.write(i * 7 % 50)

		c.Expect(result == "fine", "F55: writing to a healthy disk: %s", result)
		large.check("a healthy disk")
	}

	worked := 0

	for range 25 {
		v.Cache.FailWrites(nbdcache.Range{Start: 0, End: 2 * size})

		first := small.write(0)

		v.Cache.FailWrites()
		c.Expect(first != "fine", "F55: forcing the data to a disk that refuses it worked")

		// if the volume has become read-only, that's fine too
		if small.write(0) == "fine" {
			if !windowsForgets(c) {
				small.check("a disk that works again")
			}

			worked++
		}
	}

	c.Logf("F55: writing worked again %d of 25 times", worked)
	v.UnplugDead()
	v.Cache.Stop()
	v.Cache = nil
}

// write writes the whole file and forces it to the disk. Returns "fine" or the error.
func (w *lazyWriter) write(pause int) string {
	w.round++

	script := fmt.Sprintf(lazyWriterScript, w.c.Tool(w.name), w.round, w.v.Path(w.name), pause)

	return strings.TrimSpace(w.c.RunPS(script, 5*time.Minute).Stdout)
}

// check looks for each page on the disk, without what is only in the disk's own cache.
func (w *lazyWriter) check(when string) {
	const page, key = 4096, 32

	file := w.c.Path("medium.img")

	w.c.Must(w.v.Cache.CopyMedium(file), "copying the disk")

	disk, err := os.ReadFile(file)

	w.c.Must(err, "reading the copy")
	w.c.Must(os.Remove(file), "removing the copy")

	found := map[string]bool{}

	for at := 0; at+page <= len(disk); at += page {
		if binary.LittleEndian.Uint64(disk[at:]) == uint64(w.round) {
			found[string(disk[at:at+key])] = true
		}
	}

	var missing []int

	for at := 0; at < len(w.data); at += page {
		want := binary.LittleEndian.AppendUint64(nil, uint64(w.round))

		if !found[string(append(want, w.data[at+8:at+key]...))] {
			missing = append(missing, at/page)
		}
	}

	w.c.Expect(len(missing) == 0, "F55, %s, round %d: %d pages weren't on the disk: %v", when, w.round, len(missing), missing[:min(len(missing), 20)])
}
