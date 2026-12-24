// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B28",
		Name:   "btrfs-failed-append",
		OnlyFS: "btrfs",
		Run:    failedAppend,
		Title:  "an append to a file whose last block can't be read fails, and the file keeps its size: once the block is right again, nothing has changed",
	})
}

func failedAppend(c *harness.Ctx) {
	const whole = 2 * mib // the last block has 1000 bytes: an append to it reads it first
	files := image.Files{"tail.bin": pattern.Bytes(c.Seed, 2800, whole+1000), "other.bin": pattern.Bytes(c.Seed, 2801, mib)}
	v := c.NewVolume(harness.VolumeSpec{ID: "b28", Size: 400 * mib, HostFiles: files})
	v.Unmount()
	v.Unplug()
	last := append(bytes.Clone(files["tail.bin"][whole:]), make([]byte, 4096-1000)...)
	at := int64(-1)
	for off := int64(0); off < v.Size() && at < 0; off += 16 * mib {
		b, err := v.HostRead(off, min(16*mib, v.Size()-off))
		c.Must(err, "reading the file system")
		if i := bytes.Index(b, last); i >= 0 {
			at = off + int64(i)
		}
	}
	c.Expect(at > 0 && at%4096 == 0, "B28: the file's last block isn't in the image (%d)", at)
	at += fsOffset(c, v)
	good, err := image.ReadAt(v.Image, at, 4096) // as it is on the disk, perhaps encrypted
	c.Must(err, "reading the block")
	c.Must(image.WriteAt(v.Image, at, pattern.Bytes(c.Seed, 2802, 4096)), "damaging the block")

	v.Plug()
	v.Mount()
	size := func() string {
		return strings.TrimSpace(c.PS(fmt.Sprintf(`(Get-Item '%s').Length`, v.Path("tail.bin")), time.Minute).Stdout)
	}
	want := fmt.Sprint(len(files["tail.bin"]))
	for _, how := range []struct {
		name, options string
		length        int
	}{{"cached", "None", 100}, {"write-through", "WriteThrough", 100}, {"a long one", "None", 3 * mib}} {
		// typed: New-Object takes 'None' for useAsync = true, and such a stream sets the new size before it writes
		out := c.PS(fmt.Sprintf(`$f = [IO.FileStream]::new('%[1]s', [IO.FileMode]::Open, [IO.FileAccess]::Write, [IO.FileShare]::ReadWrite, 1, [IO.FileOptions]::%[2]s)
$null = $f.Seek(0, 'End'); $b = [byte[]]::new(%[3]d)
try { $f.Write($b, 0, $b.Length); $f.Flush(); 'WRITTEN' } catch { "FAILED $($_.Exception.GetBaseException().HResult -band 0xffff)" }
try { $f.Close() } catch { }; "LENGTH $((Get-Item '%[1]s').Length)"`, v.Path("tail.bin"), how.options, how.length), 5*time.Minute).Stdout
		c.Logf("B28: %s: %s", how.name, strings.Join(strings.Fields(out), " "))
		c.Expect(strings.Contains(out, "FAILED 23\r") || strings.Contains(out, "FAILED 23\n"), // ERROR_CRC
			"B28: %s: the append didn't fail with a data error: %s", how.name, out)
		c.Expect(strings.Contains(out, "LENGTH "+want), "B28: %s: the file had %s bytes: %s", how.name, want, strings.Join(strings.Fields(out), " "))
	}
	v.Remount()
	c.Expect(size() == want, "B28: after a remount the file has %s bytes, had %s", size(), want)
	v.Unmount()
	v.Unplug()
	c.Must(image.WriteAt(v.Image, at, good), "repairing the block")
	v.HostCheck()
	v.HostVerify(files.Tree())
	v.Done()
}
