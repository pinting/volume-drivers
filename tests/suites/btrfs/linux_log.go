// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:      "B37",
		Name:    "btrfs-linux-log",
		OnlyEnc: "none",
		Run:     testLinuxLog,
		Title: "volumes that Linux left with a log when it crashed: what programs had changed in a file and forced to the disk is " +
			"there; with a new file in the log, the volume is read-only, and nothing on the disk changes",
	})
}

// linuxLogs contains images created by Linux 7.3, by running dd with conv=fsync and then cutting the power. over.img.gz has
// a log with writes to a.bin, both in the middle and past its end. In new.img.gz the log also has a new file.
//
//go:embed linux_log
var linuxLogs embed.FS

// overHash is the hash of a.bin at the time that Linux crashed.
const overHash = "4ced400598744ed9bdbef826d2622de0f5a0ef5b1797e99ca3fa4b3251a1feaf"

const linuxLogSize = 128 * mib

func testLinuxLog(c *harness.Ctx) {
	disk, start := makeLinuxLogDisk(c, "over")
	letter := mountLogDisk(c, disk)
	hash := strings.TrimSpace(c.RunPS(renderPS(`(Get-FileHash '{{l}}:\a.bin' -Algorithm SHA256).Hash`, letter), time.Minute).Stdout)

	c.Expect(strings.EqualFold(hash, overHash), "B37: a.bin isn't what Linux forced to the disk: %s", hash)

	out := c.RunPS(renderPS(`[IO.File]::WriteAllText('{{l}}:\new.txt', 'x'); 'done'`, letter), time.Minute).Stdout

	c.Expect(strings.TrimSpace(out) == "done", "B37: the volume can't be written to once its log has been replayed: %s", out)
	unmountLogDisk(c, letter)

	part := c.Path("b37_after.img")

	c.Must(image.CopyRegion(disk, start, part, 0, linuxLogSize, true), "copying the file system")
	c.HostCheckFS(part, "B37")

	_ = os.Remove(part)
	_ = os.Remove(disk)

	disk, _ = makeLinuxLogDisk(c, "new")
	before, err := image.HashFile(disk)

	c.Must(err, "hashing the disk")

	letter = mountLogDisk(c, disk)
	out = strings.TrimSpace(c.RunPS(renderPS(tryChangesScript, letter), time.Minute).Stdout)

	c.Expect(out == "refused refused refused refused", "B37: changes to a volume with a new file in its log: %s", out)
	unmountLogDisk(c, letter)

	after, err := image.HashFile(disk)

	c.Must(err, "hashing the disk")
	c.Expect(after == before, "B37: the disk with a new file in its log was written to")

	_ = os.Remove(disk)
}

// makeLinuxLogDisk copies an image to a disk with a GPT. It returns the disk and the offset of the
// filesystem on it.
func makeLinuxLogDisk(c *harness.Ctx, name string) (string, int64) {
	packed, err := linuxLogs.ReadFile("linux_log/" + name + ".img.gz")

	c.Must(err, "reading %s", name)

	reader, err := gzip.NewReader(bytes.NewReader(packed))

	c.Must(err, "unpacking %s", name)

	content, err := io.ReadAll(reader)

	c.Must(err, "unpacking %s", name)

	part, disk := c.Path("b37_"+name+"_fs.img"), c.Path("b37_"+name+".img")

	c.Must(os.WriteFile(part, content, 0o644), "writing %s", name)

	defer os.Remove(part)

	offsets, err := image.CreateGPTDisk(disk, []image.Part{{Source: part, Size: linuxLogSize, GPT: "8300"}}, linuxLogSize+4*mib)

	c.Must(err, "making the disk")

	return disk, offsets[0]
}
