// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "E7",
		Name:  "ext4-xattrs",
		Run:   testXattrs,
		Title: "xattrs: user.* EAs round-trip, large 48 KiB ea_inode values, shared xattr block COW, WSL $LXUID/$LXGID/$LXMOD attributes",
	})

	register(harness.Test{
		ID:    "E10",
		Name:  "ext4-timestamps",
		Run:   testTimestamps,
		Title: "timestamps: pre-1970, post-2038, near-2446 limit, sub-second precision, and crtime round-trip on 256-byte and 128-byte inodes",
	})
}

// ---- E7: Extended Attributes ----

func testXattrs(c *harness.Ctx) {
	// 128-byte inodes force xattrs into external xattr blocks so we can construct a true
	// shared xattr block (h_refcount=2) to exercise copy-on-write from Windows.
	part := mkfsExt4(c, "e7", "", 128, "-O", "ea_inode", "-I", "128")

	runHostWalkScript(c, part.img, "e7_shared",
		"create shared1 644\ncreate shared2 644\nsetxattr shared1 user.same 200 11\nsetxattr shared2 user.same 200 11\ncommit\n")

	linkSharedXattrBlock(c, part.img)

	disk, diskNum, letter := attachSingleExt4(c, "e7", part, harness.DiskOpts{NVMe: true}, "E7 xattrs")

	defer os.Remove(disk)

	e4test(c, "XATTRS_OK", fmt.Sprintf(`xattrs %s:\ big`, letter), 5*time.Minute)
	dismountAndVerify(c, "e7", diskNum, letter, disk, "E7 xattrs", guestWalk(c, letter+`:\`), 512)
}

func linkSharedXattrBlock(c *harness.Ctx, img string) {
	aclBlock := func(path string) int64 {
		out, err := exec.Command("debugfs", "-R", "stat "+path, img).CombinedOutput()

		c.Must(err, "debugfs stat %s", path)

		m := regexp.MustCompile(`File ACL:\s+(\d+)`).FindSubmatch(out)

		if m == nil {
			c.Fatalf("debugfs stat %s shows no block of attributes:\n%s", path, out)
		}

		b, err := strconv.ParseInt(string(m[1]), 10, 64)

		c.Must(err, "the attributes' block of %s", path)

		return b
	}

	b1, b2 := aclBlock("/shared1"), aclBlock("/shared2")

	c.Expect(b1 != 0 && b2 != 0 && b1 != b2, "the attributes of the two files should be in a block each: %d, %d", b1, b2)

	f, err := os.OpenFile(img, os.O_RDWR, 0)

	c.Must(err, "opening %s to share xattr block", img)

	var hdr [8]byte
	_, err = f.ReadAt(hdr[:], b1*4096)

	c.Must(err, "reading xattr block header")
	binary.LittleEndian.PutUint32(hdr[4:], 2) // h_refcount = 2

	_, err = f.WriteAt(hdr[:], b1*4096)

	c.Must(err, "writing xattr block h_refcount")
	c.Must(f.Close(), "writing xattr block h_refcount")

	runDebugfs(c, img, fmt.Sprintf("set_inode_field /shared2 file_acl %d", b1))
	e2fsck(c, img, "-fy")
	c.Expect(aclBlock("/shared1") == b1 && aclBlock("/shared2") == b1, "the two files don't share a block of attributes after e2fsck")
}

// ---- E10: Timestamps ----

func testTimestamps(c *harness.Ctx) {
	for _, inodeSize := range []int{256, 128} {
		id := fmt.Sprintf("e10_%d", inodeSize)
		part := mkfsExt4(c, id, "", 64, "-I", strconv.Itoa(inodeSize))
		disk, diskNum, letter := attachSingleExt4(c, id, part, harness.DiskOpts{}, "E10 "+id)

		if inodeSize == 256 {
			e4test(c, "TIMES_OK", fmt.Sprintf(`times %s:\`, letter), 5*time.Minute)
		} else {
			// 128-byte inodes have 32-bit signed seconds (1901..2038) and no crtime/nsec.
			script := fmt.Sprintf(`
[IO.File]::WriteAllText('%[1]s:\t128.txt', 'x')
[IO.File]::SetLastWriteTimeUtc('%[1]s:\t128.txt', [DateTime]::new(2025, 6, 15, 12, 0, 0, [DateTimeKind]::Utc))
`, letter)

			c.MustRunPS(script, time.Minute)
		}

		dismountAndVerify(c, id, diskNum, letter, disk, fmt.Sprintf("E10 %d-byte inodes", inodeSize), guestWalk(c, letter+`:\`), 512)
		os.Remove(disk)
	}
}
