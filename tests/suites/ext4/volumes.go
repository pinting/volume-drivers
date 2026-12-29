// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
)

// waitVolumes waits until WinExt4 has mounted this number of volumes on a disk, and returns them by
// partition number. All of them need to have a drive letter.
func waitVolumes(c *harness.Ctx, disk, count int, what string) map[int]ext4fs.Volume {
	var found map[int]ext4fs.Volume

	wait.Until(2*time.Minute, 2*time.Second, func() bool {
		found = listVolumes(c, disk)

		return len(found) >= count && !hasVolumeWithoutLetter(found)
	})

	c.Expect(len(found) == count, "%s: WinExt4 mounted %d volume(s) on disk %d, want %d: %v\n%s",
		what, len(found), disk, count, found, report.Tail(ext4fs.ReadLog(c.Guest), 3000))

	c.Expect(!hasVolumeWithoutLetter(found), "%s: a partition got no drive letter: %v", what, found)

	return found
}

// waitSettled returns a disk's volumes once there haven't been any new ones for a while. This is
// for when we don't know how many of them the driver is going to refuse.
func waitSettled(c *harness.Ctx, disk int) map[int]ext4fs.Volume {
	var mounted map[int]ext4fs.Volume

	since := time.Now()

	wait.Until(time.Minute, time.Second, func() bool {
		now := listVolumes(c, disk)

		if len(now) != len(mounted) {
			since = time.Now()
		}

		mounted = now

		return time.Since(since) > 15*time.Second
	})

	return mounted
}

func listVolumes(c *harness.Ctx, disk int) map[int]ext4fs.Volume {
	all, err := ext4fs.ListVolumes(c.Guest)

	c.Must(err, "listing WinExt4 volumes")

	volumes := map[int]ext4fs.Volume{}

	for _, volume := range all {
		if volume.Disk == disk {
			volumes[volume.Part] = volume
		}
	}

	return volumes
}

func hasVolumeWithoutLetter(volumes map[int]ext4fs.Volume) bool {
	for _, volume := range volumes {
		if volume.Letter() == "" {
			return true
		}
	}

	return false
}

// checkDisk checks all ext4 partitions on a disk using e2fsck -fn. If requireClean is set it also
// checks that dumpe2fs says the filesystem is clean, without needs_recovery.
func checkDisk(c *harness.Ctx, disk, what string, requireClean bool) {
	images := extractPartitions(c, disk)

	c.Expect(len(images) > 0, "%s: no ext4 partitions found on %s", what, disk)

	for i, img := range images {
		name := fmt.Sprintf("%s (fs %d)", what, i)

		checkClean(c, img, name)

		if requireClean {
			checkDismounted(c, img, name)
		}

		os.Remove(img)
	}
}

var cleanStateRE = regexp.MustCompile(`Filesystem state:\s+clean`)

func checkDismounted(c *harness.Ctx, img, what string) {
	result, err := hostexec.Must(nil, "dumpe2fs", "-h", img)

	c.Must(err, "%s: dumpe2fs", what)

	header := result.Output()

	c.Expect(cleanStateRE.MatchString(header) && !strings.Contains(header, "needs_recovery"),
		"%s: filesystem not left clean:\n%s", what, report.Head(header, 2000))
}

// extractPartition copies the only ext4 partition on a disk to a file.
func extractPartition(c *harness.Ctx, disk, what string) string {
	images := extractPartitions(c, disk)

	c.Expect(len(images) == 1, "%s: expected 1 ext4 partition, found %d", what, len(images))

	return images[0]
}

// extractPartitions looks for an ext4 superblock at each MiB of a disk, and copies each filesystem
// to a file.
func extractPartitions(c *harness.Ctx, disk string) []string {
	file, err := os.Open(disk)

	c.Must(err, "opening %s", disk)

	defer file.Close()

	info, err := file.Stat()

	c.Must(err, "stat %s", disk)

	var images []string

	superblock := make([]byte, 1024)

	for offset := int64(0); offset+2048 <= info.Size(); {
		_, err := file.ReadAt(superblock, offset+1024)

		c.Must(err, "reading %s", disk)

		size := getFileSystemSize(superblock)

		if size <= 0 || offset+size > info.Size() {
			offset += image.MiB

			continue
		}

		img := c.Path(fmt.Sprintf("%s_fs%d.img", filepath.Base(disk), len(images)))

		os.Remove(img)
		c.Must(image.CopyRegion(disk, offset, img, 0, size, true), "extracting ext4 partition at offset %d", offset)

		images = append(images, img)
		offset += (size + image.MiB - 1) / image.MiB * image.MiB
	}

	return images
}

// getFileSystemSize returns the size of the filesystem, or 0 if this isn't a superblock.
func getFileSystemSize(superblock []byte) int64 {
	const incompat64Bit = 0x80

	if superblock[56] != 0x53 || superblock[57] != 0xef {
		return 0
	}

	blockShift := binary.LittleEndian.Uint32(superblock[24:])

	if blockShift > 6 { // 64 KiB
		return 0
	}

	return countBlocks(superblock, binary.LittleEndian.Uint32(superblock[96:])&incompat64Bit != 0) << (10 + blockShift)
}

func countBlocks(superblock []byte, is64Bit bool) int64 {
	blocks := int64(binary.LittleEndian.Uint32(superblock[4:]))

	if is64Bit {
		blocks |= int64(binary.LittleEndian.Uint32(superblock[0x150:])) << 32
	}

	return blocks
}
