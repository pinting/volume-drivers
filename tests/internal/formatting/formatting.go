// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Package formatting checks that the programs which format a device (mkext4, mkbtrfs and winluks
// format) only ever write to the device they were told to. The suites run each check with their own
// program.
package formatting

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

const (
	mib        = 1 << 20
	sector     = 512
	passphrase = "a new container"
)

// Tool is one of the programs.
type Tool struct {
	Name    string
	program string
	command string // comes before the device
	fs      string // what it creates, or "" for a container
}

var (
	// Mkext4 creates ext4.
	Mkext4 = Tool{Name: "mkext4", program: `C:\opt\volume-drivers\winext4\bin\mkext4.exe`, fs: "ext4"}
	// Mkbtrfs creates Btrfs.
	Mkbtrfs = Tool{Name: "mkbtrfs", program: "mkbtrfs.exe", fs: "btrfs"}
	// Winluks creates a LUKS container.
	Winluks = Tool{Name: "winluks format", program: `C:\opt\volume-drivers\winluks\bin\winluks.exe`, command: "format "}
)

// run formats a device without asking.
func (t Tool) run(c *harness.Ctx, device string) (int, string) {
	return c.Run(vm.Quote(passphrase)+" | & "+t.program+" "+t.command+vm.Quote(device)+" --yes 2>&1", 5*time.Minute)
}

func (t Tool) mustRun(c *harness.Ctx, device string) {
	rc, out := t.run(c, device)

	c.Expect(rc == 0, "%s %s: exit code %d:\n%s", t.Name, device, rc, out)
}

func (t Tool) mustRefuse(c *harness.Ctx, device, what string) {
	rc, out := t.run(c, device)
	known := strings.Contains(out, "in use") || strings.Contains(out, "belongs to another driver") ||
		strings.Contains(out, "several devices") || strings.Contains(out, "reserved")

	c.Expect(rc != 0 && known, "%s %s, which is %s: exit code %d:\n%s", t.Name, device, what, rc, out)
	c.Logf("%s refuses %s, which is %s", t.Name, device, what)
}

// checkResult checks on the host that the program has formatted this part of the disk.
func (t Tool) checkResult(c *harness.Ctx, disk string, offset, size int64) {
	img := c.Path("formatted.img")

	defer os.Remove(img)

	os.Remove(img)
	c.Must(image.CopyRegion(disk, offset, img, 0, size, true), "copying the partition")

	if t.fs == "" {
		_, err := luks.Read("formatted", img, []byte(passphrase))

		c.Must(err, "reading the new container with cryptsetup")

		return
	}

	fsys, err := fs.Lookup(t.fs)

	c.Must(err, "file system")
	checkFS(c, fsys, img, "the new volume")
}

func checkFS(c *harness.Ctx, fsys fs.FileSystem, img, what string) {
	ok, out, err := fsys.Check(img)

	c.Must(err, "%s: checking on the host", what)
	c.Expect(ok, "%s: the host found problems:\n%s", what, out)
}

// eject removes a disk the way a user would, so that nothing is left in Windows' cache.
func eject(c *harness.Ctx, id string) {
	c.EjectIdle(id)
	c.Detach(id)
}

// region is a part of a disk.
type region struct {
	offset, size int64
}

func (r region) end() int64 {
	return r.offset + r.size
}

// findNumber returns the number that Windows gave to the partition at this offset. It doesn't have
// to be its number in the partition table.
func findNumber(c *harness.Ctx, disk int, offset int64) int {
	out := c.MustRunPS(fmt.Sprintf(`for ($i = 0; $i -lt 30; $i++) {
    $p = Get-Partition -DiskNumber %d -ErrorAction SilentlyContinue | Where-Object Offset -eq %d
    if ($p) { break }
    Start-Sleep 1
}
$p.PartitionNumber`, disk, offset), 2*time.Minute)

	var number int

	_, err := fmt.Sscan(out, &number)

	c.Must(err, "no partition at %d on disk %d: %q", offset, disk, out)

	return number
}
