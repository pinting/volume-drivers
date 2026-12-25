// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func waitExt4Volumes(c *harness.Ctx, diskNum, wantCount int, what string) map[int]ext4fs.Volume {
	var found map[int]ext4fs.Volume

	wait.Until(2*time.Minute, 2*time.Second, func() bool {
		vols, err := ext4fs.ListVolumes(c.Guest)

		c.Must(err, "listing WinExt4 volumes")

		found = map[int]ext4fs.Volume{}

		for _, v := range vols {
			if v.Disk == diskNum {
				found[v.Part] = v
			}
		}

		ready := len(found) >= wantCount

		for _, v := range found {
			ready = ready && v.Letter() != ""
		}

		return ready
	})

	c.Expect(len(found) == wantCount, "%s: WinExt4 mounted %d volume(s) on disk %d, want %d: %v\n%s",
		what, len(found), diskNum, wantCount, found, report.Tail(ext4fs.ReadLog(c.Guest), 3000))

	for part, v := range found {
		c.Expect(v.Letter() != "", "%s: partition %d (%s) got no drive letter", what, part, v.GUID)
	}

	return found
}

// e4test runs a command of e4test.exe, which has to exit with 0 and print ok.
func e4test(c *harness.Ctx, ok, args string, timeout time.Duration) string {
	rc, out := c.Run(fmt.Sprintf(`cmd /c "%s %s 2>&1"`, c.Tool("e4test.exe"), args), timeout)

	c.Expect(rc == 0 && strings.Contains(out, ok), "e4test %s failed (%d; %s expected):\n%s", args, rc, ok, report.Tail(out, 3000))

	return out
}

// ejectAndDetach safely removes a USB disk that nothing uses, and unplugs it.
func ejectAndDetach(c *harness.Ctx, id string) {
	c.EjectIdle(id)
	c.Detach(id)
	c.Must(c.Guest.WaitDiskGone(vm.GetSerial(id), time.Minute), "unplugging")
}

// dismountAndDetach locks, dismounts, offlines, and detaches a single-partition ext4 disk.
func dismountAndDetach(c *harness.Ctx, id string, diskNum int, letter string) {
	c.Must((ext4fs.Ext4{}).UnmountOwnVolume(c.Guest, diskNum, letter), "unmounting %s (%s:)", id, letter)
	c.Detach(id)
}

// extractExt4Partitions scans disk at MiB boundaries for ext4 superblocks and extracts each
// partition into a temporary file on the host.
func extractExt4Partitions(c *harness.Ctx, disk string) []string {
	f, err := os.Open(disk)

	c.Must(err, "opening %s", disk)

	defer f.Close()

	st, err := f.Stat()

	c.Must(err, "stat %s", disk)

	var out []string
	sb := make([]byte, 1024)

	for off := int64(0); off+2048 <= st.Size(); off += image.MiB {
		if _, err := f.ReadAt(sb, off+1024); err != nil {
			break
		}

		if sb[56] != 0x53 || sb[57] != 0xef {
			continue
		}

		bs := int64(1024) << binary.LittleEndian.Uint32(sb[24:])
		blocks := int64(binary.LittleEndian.Uint32(sb[4:]))

		if binary.LittleEndian.Uint32(sb[96:])&0x80 != 0 { // INCOMPAT_64BIT
			blocks |= int64(binary.LittleEndian.Uint32(sb[0x150:])) << 32
		}

		size := blocks * bs

		if bs > 65536 || size <= 0 || off+size > st.Size() {
			continue
		}

		img := c.Path(fmt.Sprintf("%s_fs%d.img", filepath.Base(disk), len(out)))

		os.Remove(img)
		c.Must(image.CopyRegion(disk, off, img, 0, size, true), "extracting ext4 partition at offset %d", off)

		out = append(out, img)
		off += (size+image.MiB-1)/image.MiB*image.MiB - image.MiB
	}

	return out
}

// verifyAllClean checks every ext4 partition on disk with e2fsck -fn and (when requireClean)
// verifies dumpe2fs reports a clean filesystem state without needs_recovery.
func verifyAllClean(c *harness.Ctx, disk, what string, requireClean bool) {
	imgs := extractExt4Partitions(c, disk)

	c.Expect(len(imgs) > 0, "%s: no ext4 partitions found on %s", what, disk)

	cleanRE := regexp.MustCompile(`Filesystem state:\s+clean`)

	for i, img := range imgs {
		expectClean(c, img, fmt.Sprintf("%s (fs %d)", what, i))

		if requireClean {
			dump, _ := exec.Command("dumpe2fs", "-h", img).CombinedOutput()

			c.Expect(cleanRE.Match(dump) && !strings.Contains(string(dump), "needs_recovery"),
				"%s (fs %d): filesystem not left clean:\n%s", what, i, report.Head(string(dump), 2000))
		}

		os.Remove(img)
	}
}

// singlePartition extracts the only ext4 partition of a disk.
func singlePartition(c *harness.Ctx, disk, what string) (img string) {
	imgs := extractExt4Partitions(c, disk)

	c.Expect(len(imgs) == 1, "%s: expected 1 ext4 partition, found %d", what, len(imgs))

	return imgs[0]
}

// dismountAndVerify cleanly dismounts a single-partition ext4 disk, runs e2fsck -fn,
// and optionally compares the host core's walk against the guest's last walk.
func dismountAndVerify(c *harness.Ctx, id string, diskNum int, letter, disk, what string, guestTree ext4img.Tree, sector int) {
	dismountAndDetach(c, id, diskNum, letter)

	img := singlePartition(c, disk, what)

	defer os.Remove(img)

	expectClean(c, img, what)

	if guestTree != nil {
		hostTree := hostManifest(c, img, max(sector, 512))

		expectManifest(c, what+" (host vs Windows)", hostTree, guestTree)
	}
}

// attachSingleExt4 wraps a freshly made ext4 image in an MBR disk, removes the intermediate
// partition image, attaches the disk, and returns (diskPath, diskNum, driveLetter).
func attachSingleExt4(c *harness.Ctx, id string, part ext4Part, opts harness.DiskOpts, what string) (string, int, string) {
	sector := opts.Sector

	if sector == 0 {
		sector = 512
	}

	disk := wrapMBR(c, id, part, sector)

	os.Remove(part.img)

	diskNum := c.Attach(id, disk, opts)
	letter := waitExt4Volumes(c, diskNum, 1, what)[1].Letter()

	return disk, diskNum, letter
}
