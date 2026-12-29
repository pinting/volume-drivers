// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:    "E7",
		Name:  "ext4-xattrs",
		Run:   testXattrs,
		Title: "xattrs: user.* EAs round-trip, large 48 KiB ea_inode values, shared xattr block COW, WSL $LXUID/$LXGID/$LXMOD attributes",
	})
}

func testXattrs(c *harness.Ctx) {
	// With 128-byte inodes all xattrs are in external blocks. So we can create one that's actually
	// shared (h_refcount=2), to test copy-on-write from Windows.
	part := makePartition(c, "e7", "", 128, "-O", "ea_inode", "-I", "128")

	changeWithWalker(c, part.image, "e7_shared",
		"create shared1 644",
		"create shared2 644",
		"create odd 644",
		"create locked 644",
		"setxattr shared1 user.same 200 11",
		"setxattr shared2 user.same 200 11",
		"commit",
	)

	shareXattrBlock(c, part.image)

	// Only links and devices keep their streams there. So a volume with this is damaged, although
	// e2fsck doesn't mind.
	changeWithDebugfs(c, part.image, "ea_set /odd trusted.DosStream.odd:$DATA x")

	// version of the format, followed by something that isn't a descriptor
	rights := c.Path("e7_rights.bin")

	c.Must(os.WriteFile(rights, append([]byte{1, 0, 1, 0, 0, 0, 2, 0}, make([]byte, 60)...), 0o644), "writing %s", rights)
	changeWithDebugfs(c, part.image, "ea_set -f "+rights+" /locked security.NTACL")
	os.Remove(rights)

	d := attachDisk(c, "e7", "E7 xattrs", part, harness.DiskOpts{NVMe: true})

	d.runTool("XATTRS_OK", `xattrs {{l}}:\ big`, 5*time.Minute)
	overwriteOddFile(c, d)
	repairRights(c, d)
	d.finish(d.readTree())
}

// overwriteOddFile overwrites a file with an attribute that looks like a stream but isn't one. This
// used to send the driver into an infinite loop while looking for streams to remove.
func overwriteOddFile(c *harness.Ctx, d *testDisk) {
	streams := strings.TrimSpace(d.mustRunPS(`
[IO.File]::WriteAllText('{{l}}:\odd', 'new')
(Get-Item -LiteralPath '{{l}}:\odd' -Stream *).Stream -join ' '`, time.Minute))

	c.Expect(streams == ":$DATA", "the file with a stream in the wrong namespace has these streams: %s", streams)
}

// repairRights checks that an administrator can set new access rights for a file if those on the
// disk are damaged. Previously nobody could do anything with a file like this. icacls also adds the
// ones inherited from the root.
func repairRights(c *harness.Ctx, d *testDisk) {
	got := strings.TrimSpace(d.mustRunPS(`
$f = '{{l}}:\locked'
$before = (Get-Acl -LiteralPath $f).Access.Count
icacls $f /grant 'Users:(R)' | Out-Null
"$before $((Get-Acl -LiteralPath $f).Access.Count)"
[IO.File]::Delete($f)
Test-Path -LiteralPath $f`, time.Minute))

	c.Expect(strings.Join(strings.Fields(got), " ") == "1 3 False", "a file with damaged access rights: %s", got)
}

// shareXattrBlock makes shared2 use the xattr block of shared1.
func shareXattrBlock(c *harness.Ctx, img string) {
	first, second := findXattrBlock(c, img, "/shared1"), findXattrBlock(c, img, "/shared2")

	c.Expect(first != 0 && second != 0 && first != second,
		"the attributes of the two files should be in a block each: %d, %d", first, second)

	setReferences(c, img, first, 2)
	changeWithDebugfs(c, img, fmt.Sprintf("set_inode_field /shared2 file_acl %d", first))
	repair(c, img, "-fy")
	c.Expect(findXattrBlock(c, img, "/shared1") == first && findXattrBlock(c, img, "/shared2") == first,
		"the two files don't share a block of attributes after e2fsck")
}

var xattrBlockRE = regexp.MustCompile(`File ACL:\s+(\d+)`)

func findXattrBlock(c *harness.Ctx, img, file string) int64 {
	result, err := hostexec.Must(nil, "debugfs", "-R", "stat "+file, img)

	c.Must(err, "debugfs stat %s", file)

	found := xattrBlockRE.FindStringSubmatch(result.Output())

	c.Expect(found != nil, "debugfs stat %s shows no block of attributes:\n%s", file, result.Output())

	block, err := strconv.ParseInt(found[1], 10, 64)

	c.Must(err, "the attributes' block of %s", file)

	return block
}

// setReferences sets the number of files using an xattr block (h_refcount).
func setReferences(c *harness.Ctx, img string, block int64, count uint32) {
	file, err := os.OpenFile(img, os.O_RDWR, 0)

	c.Must(err, "opening %s to share xattr block", img)

	defer file.Close()

	_, err = file.WriteAt(binary.LittleEndian.AppendUint32(nil, count), block*4096+4)

	c.Must(err, "writing xattr block h_refcount")
}
