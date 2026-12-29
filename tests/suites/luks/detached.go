// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

// skipDeviceCheck makes winluks.exe skip its own check of what's on a device, so that the driver
// has to do this.
var skipDeviceCheck = map[string]string{"WINLUKS_TEST_SKIP_DEVICE_CHECK": "1"}

// checkDetachedOnNTFS uses a detached header with the wrong device, which can happen because disk
// numbers change when disks are added or removed. If the device has a filesystem or a partition
// table it has to be refused without changing anything, both by winluks.exe and by the driver
// (skipping the check in winluks.exe).
//
// Windows sometimes writes to a mounted NTFS volume by itself, i.e. to its log or System Volume
// Information, even if nothing has happened for a while. So if a disk has changed we try again with
// a new one. If it was us who had written to it, this would happen every time.
func checkDetachedOnNTFS(c *harness.Ctx) {
	const tries = 3

	for try := 1; try <= tries; try++ {
		if isLeftAlone(c, fmt.Sprintf("l2plain%d", try)) {
			return
		}

		c.Logf("the plain disk changed (disk %d of %d)", try, tries)
	}

	c.Fatalf("a refused open changed the disk, %d times", tries)
}

func isLeftAlone(c *harness.Ctx, id string) bool {
	disk := c.Path(id + ".img")

	c.Must(image.CreateSparse(disk, 64*MiB), "making %s", id)

	defer os.Remove(disk)

	number := c.Attach(id, disk, harness.DiskOpts{})
	letter := c.NextLetter()

	c.MustRunPS(fmt.Sprintf("Get-Disk -Number %d | Initialize-Disk -PartitionStyle MBR -PassThru | "+
		"New-Partition -UseMaximumSize -DriveLetter %s | Format-Volume -FileSystem NTFS -NewFileSystemLabel BASE -Confirm:$false | Out-Null",
		number, letter), 10*time.Minute)

	before := waitSettled(c, letter, disk)

	// if it was mounted, opening it exclusively would fail before the driver gets to do its own check
	openDetached(c, fmt.Sprintf("disk%dp1", number), "not the data of this container", nil)

	wholeDisk := fmt.Sprintf("disk%d", number)

	openDetached(c, wholeDisk, "not the data of this container", nil)
	openDetached(c, wholeDisk, "partition table, a file system or another container", skipDeviceCheck)
	c.ExpectNoneOpen("a refused open left a volume behind")
	c.Detach(id)

	changes := listChanges(before, readImage(c, disk))

	for _, change := range changes[:min(len(changes), 20)] {
		c.Logf("%s: %s", id, change)
	}

	return len(changes) == 0
}

func readImage(c *harness.Ctx, disk string) []byte {
	data, err := os.ReadFile(disk)

	c.Must(err, "reading %s", disk)

	return data
}

// listChanges describes the differences between two images of a disk, i.e. where they are, how much
// has changed, and what's there now. NTFS records start with a signature, which is FILE, INDX, or
// RSTR and RCRD in its log.
func listChanges(before, after []byte) []string {
	const record = 1024

	var changes []string

	for at := 0; at < len(before); at += record {
		was, is := before[at:at+record], after[at:at+record]

		if bytes.Equal(was, is) {
			continue
		}

		count, first := 0, -1

		for i := range was {
			if was[i] != is[i] {
				count++

				if first < 0 {
					first = i
				}
			}
		}

		changes = append(changes, fmt.Sprintf("%d bytes from %#x on changed, in a record that begins with %q",
			count, at+first, is[:4]))
	}

	return changes
}

// waitSettled waits until Windows no longer writes anything to a volume, and returns the contents
// of its disk.
func waitSettled(c *harness.Ctx, letter, disk string) []byte {
	c.Flush(letter)

	data := readImage(c, disk)

	for range 10 {
		time.Sleep(3 * time.Second)
		c.Flush(letter)

		before := data
		data = readImage(c, disk)

		if bytes.Equal(data, before) {
			break
		}
	}

	return data
}

// openDetached checks that a device is refused for this reason.
func openDetached(c *harness.Ctx, device, reason string, env map[string]string) {
	args := "open " + device + " --header " + c.Tool("l2_header.img") + " --no-letter"
	code, out := c.Winluks(args, vm.WinluksOpts{Passphrase: harness.Pass(passphrase), Env: env})
	refused := code == 3 || env != nil && code != 0

	c.Expect(refused && strings.Contains(out, reason), "detached header on %s, environment %v: exit code %d, not refused with %q:\n%s",
		device, env, code, reason, out)
}

// checkDetachedOnBtrfs does the same for a disk that's completely used for Btrfs, which has its
// superblock at 64 KiB. We only write the magic number, so that WinBtrfs doesn't mount it and it's
// not in use.
func checkDetachedOnBtrfs(c *harness.Ctx) {
	disk := c.Path("l2btrfs.img")

	c.Must(image.CreateSparse(disk, 64*MiB), "making the Btrfs disk")
	c.Must(image.WriteAt(disk, 64*1024+64, []byte("_BHRfS_M")), "writing Btrfs' magic")

	before := hashImage(c, disk)
	device := fmt.Sprintf("disk%d", c.Attach("l2btrfs", disk, harness.DiskOpts{}))

	openDetached(c, device, "a Btrfs file system", nil)
	openDetached(c, device, "partition table, a file system or another container", skipDeviceCheck)
	c.ExpectNoneOpen("a refused open left a volume behind")
	c.Detach("l2btrfs")
	c.Expect(hashImage(c, disk) == before, "a refused open changed the Btrfs disk")
}
