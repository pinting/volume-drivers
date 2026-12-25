// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "B28",
		Name:  "btrfs-failed-append",
		Run:   testFailedAppend,
		Title: "an append to a file whose last block can't be read fails, and the file keeps its size: once the block is right again, nothing has changed",
	})
}

const (
	tailStart = 2 * mib // where the last block of tail.bin starts
	tailSize  = 1000    // and how much it has: an append to it reads it first
)

// appendScript appends to a file. (Typed: New-Object takes 'None' for useAsync = true, and such a stream sets the new
// size before it writes.)
const appendScript = `
$f = [IO.FileStream]::new('{{path}}', [IO.FileMode]::Open, [IO.FileAccess]::Write, [IO.FileShare]::ReadWrite, 1,
    [IO.FileOptions]::{{options}})
$null = $f.Seek(0, 'End')
$b = [byte[]]::new({{length}})
try {
    $f.Write($b, 0, $b.Length)
    $f.Flush()
    'WRITTEN'
} catch {
    "FAILED $($_.Exception.GetBaseException().HResult -band 0xffff)"
}
try { $f.Close() } catch { }
"LENGTH $((Get-Item '{{path}}').Length)"`

func testFailedAppend(c *harness.Ctx) {
	files := image.Files{
		"tail.bin":  pattern.Bytes(c.Seed, 2800, tailStart+tailSize),
		"other.bin": pattern.Bytes(c.Seed, 2801, mib),
	}

	v := c.NewVolume(harness.VolumeSpec{ID: "b28", Size: 400 * mib, HostFiles: files})

	v.Eject()

	at := findFSOffset(c, v) + findTail(c, v, files["tail.bin"][tailStart:])
	good, err := image.ReadAt(v.Image, at, 4096) // as it is on the disk, perhaps encrypted

	c.Must(err, "reading the block")
	c.Must(image.WriteAt(v.Image, at, pattern.Bytes(c.Seed, 2802, 4096)), "damaging the block")
	v.Insert()
	checkAppends(c, v)
	v.Remount()

	script := fmt.Sprintf(`(Get-Item '%s').Length`, v.Path("tail.bin"))
	size := strings.TrimSpace(c.RunPS(script, time.Minute).Stdout)

	c.Expect(size == strconv.Itoa(tailStart+tailSize), "B28: after a remount the file has %s bytes", size)
	v.Eject()
	c.Must(image.WriteAt(v.Image, at, good), "repairing the block")
	v.HostCheck()
	v.HostVerify(files.Hash())
	v.Done()
}

// findTail finds the file's last block in the file system.
func findTail(c *harness.Ctx, v *harness.Volume, tail []byte) int64 {
	const piece = 16 * mib

	block := append(bytes.Clone(tail), make([]byte, 4096-len(tail))...)

	for off := int64(0); off < v.Size(); off += piece {
		content, err := v.ReadOnHost(off, min(piece, v.Size()-off))

		c.Must(err, "reading the file system")

		if i := bytes.Index(content, block); i >= 0 {
			c.Expect(i%4096 == 0, "B28: the file's last block is at %d", off+int64(i))

			return off + int64(i)
		}
	}

	c.Fatalf("B28: the file's last block isn't in the image")

	return 0
}

// checkAppends: each append fails with a data error, and the file keeps its size.
func checkAppends(c *harness.Ctx, v *harness.Volume) {
	want := fmt.Sprintf("LENGTH %d", tailStart+tailSize)

	for _, how := range []struct{ name, options, length string }{
		{name: "cached", options: "None", length: "100"},
		{name: "write-through", options: "WriteThrough", length: "100"},
		{name: "a long one", options: "None", length: "3MB"},
	} {
		out := joinLines(c.RunPS(harness.RenderPS(appendScript, map[string]string{
			"path":    v.Path("tail.bin"),
			"options": how.options,
			"length":  how.length,
		}), 5*time.Minute).Stdout)

		c.Logf("B28: %s: %s", how.name, out)
		c.Expect(strings.Contains(out, "FAILED 23 "),
			"B28: %s: the append didn't fail with a data error: %s", how.name, out) // ERROR_CRC

		c.Expect(strings.HasSuffix(out, want), "B28: %s: not %s: %s", how.name, want, out)
	}
}
