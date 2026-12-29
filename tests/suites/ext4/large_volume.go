// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "E13",
		Name:  "ext4-largevol",
		Run:   testLargeVolume,
		Title: "large volumes: 18 TiB sparse GPT disk with 64bit (>2^32 4 KiB blocks), structures and reads/writes verified past 16 TiB",
	})
}

func testLargeVolume(c *harness.Ctx) {
	const (
		size      = 18 * image.TiB
		blockSize = 4096
	)

	disk := c.SharedRAMPath("e13_18t.disk") // the other test disks are on ext4, which doesn't support files over 16 TiB

	c.Must(os.MkdirAll(filepath.Dir(disk), 0o755), "creating a folder for the disk")
	os.Remove(disk)

	defer os.Remove(disk)

	offsets, err := image.CreateGPTDisk(disk, []image.Part{{Size: size, GPT: "8300"}}, size+8*image.MiB)

	c.Must(err, "creating 18 TiB sparse GPT disk")

	_, err = hostexec.Must(nil, "mkfs.ext4", "-F", "-q", "-L", "e13_18t", "-b", strconv.Itoa(blockSize), "-O", "64bit",
		"-i", "67108864", "-E", fmt.Sprintf("offset=%d,lazy_itable_init=0,lazy_journal_init=0", offsets[0]),
		disk, strconv.FormatInt(size/blockSize, 10))

	c.Must(err, "mkfs.ext4 18 TiB")

	d := &testDisk{
		c:    c,
		id:   "e13",
		what: "E13 18 TiB",
		path: disk,
	}

	d.attach(harness.DiskOpts{NVMe: true})
	c.Logf("E13: %s", strings.TrimSpace(d.runTool("LARGE_OK", "large {{l}}:", 10*time.Minute)))
	d.dismount()

	superblock, err := image.ReadAt(disk, offsets[0]+1024, 1024)

	c.Must(err, "reading 18 TiB superblock")

	blocks := countBlocks(superblock, true)

	c.Expect(blocks > 1<<32, "E13 block count %d does not exceed 2^32", blocks)
	c.Logf("E13 verified: %d blocks (%.2f TiB)", blocks, float64(blocks*blockSize)/(1<<40))
}
