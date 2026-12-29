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
	register(harness.Test{
		ID:      "B37",
		Name:    "btrfs-linux-log",
		OnlyEnc: "none",
		Run:     testLinuxLog,
		Title: "volumes that Linux left with a log when it crashed: what programs had changed in a file and forced to the disk is " +
			"there, also a file that was new, and the volume can be changed afterwards",
	})
}

// linuxLogs contains images created by Linux 7.3, by running dd with conv=fsync and then cutting the power. over.img.gz has
// a log with writes to a.bin, both in the middle and past its end. In new.img.gz the log also has a new file.
//
//go:embed linux_log
var linuxLogs embed.FS

// overHash is the hash of a.bin at the time that Linux crashed.
const overHash = "4ced400598744ed9bdbef826d2622de0f5a0ef5b1797e99ca3fa4b3251a1feaf"

// newHash is the hash of new.bin, which was only in the log.
const newHash = "3076b329352d06460a71d244b40965935f26e42c11a78b2f4960af119f93df19"

const linuxLogSize = 128 * mib

func testLinuxLog(c *harness.Ctx) {
	checkLinuxLog(c, "over", "a.bin", overHash)
	checkLinuxLog(c, "new", "new.bin", newHash)
}

// checkLinuxLog mounts an image, checks the hash of the file that Linux forced to the disk, and then
// changes the volume and has it checked on the host.
func checkLinuxLog(c *harness.Ctx, name, file, want string) {
	disk, start := makeLinuxLogDisk(c, name)
	letter := mountLogDisk(c, disk)
	hash := strings.TrimSpace(c.RunPS(renderPS(`(Get-FileHash '{{l}}:\`+file+`' -Algorithm SHA256).Hash`, letter), time.Minute).Stdout)

	c.Expect(strings.EqualFold(hash, want), "B37: %s of the image %s isn't what Linux forced to the disk: %s", file, name, hash)

	out := c.RunPS(renderPS(`[IO.File]::WriteAllText('{{l}}:\new.txt', 'x'); 'done'`, letter), time.Minute).Stdout

	c.Expect(strings.TrimSpace(out) == "done", "B37: the volume can't be written to once the log of the image %s has been replayed: %s", name, out)
	unmountLogDisk(c, letter)

	part := c.Path("b37_after.img")

	c.Must(image.CopyRegion(disk, start, part, 0, linuxLogSize, true), "copying the filesystem")
	c.HostCheckFS(part, "B37")

	_ = os.Remove(part)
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
