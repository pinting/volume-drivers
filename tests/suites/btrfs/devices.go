// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B18",
		Name:    "btrfs-devices",
		OnlyEnc: "none",
		Run:     testDevices,
		Title: "a file system moves to other disks: disks are added and removed, which is also stopped half way or refused for want of " +
			"room, one is shrunk and grown; the files stay, and in the end Linux finds the file system whole on one of the new disks",
	})
}

// movingArray is a filesystem that gets moved between disks, along with what's on it.
type movingArray struct {
	*array
	want image.Tree
}

// addedDisk is the space that Btrfs can use on the disks that get added. They're a bit larger, but
// not by a whole sector of the filesystem.
const addedDisk = 384 * mib

// getAddedImage returns the path of the image for the disk that gets added as device i.
func (a *array) getAddedImage(i int) string {
	return a.c.Path(fmt.Sprintf("%s_added%d.img", a.id, i))
}

// plugInNew attaches a new empty disk, to be added as device i, and returns its disk number in
// Windows.
func (a *array) plugInNew(i int) int {
	a.c.Must(image.CreateSparse(a.getAddedImage(i), addedDisk+3*512), "making a disk")

	return a.c.Attach(fmt.Sprintf("%sa%d", a.id, i), a.getAddedImage(i), harness.DiskOpts{})
}

func testDevices(c *harness.Ctx) {
	a := &movingArray{array: newArray(c, "b18", "single", 1), want: image.Tree{}}

	for i := range 6 {
		a.addFile(fmt.Sprintf("old%d.bin", i), 20*mib+i*1001)
	}

	for i := 2; i <= 3; i++ {
		runTool(c, "adddev", fmt.Sprintf("%s %d", a.letter, a.plugInNew(i)))
	}

	sizes := checkDevices(c, a.array, 1, 2, 3)

	c.Expect(sizes[1] == addedDisk && sizes[2] == addedDisk, "B18: the added disks have %v bytes, not %d", sizes[1:], addedDisk)

	for i := range 3 {
		a.addFile(fmt.Sprintf("new%d.bin", i), 15*mib+i*1001)
	}

	a.checkBalances()
	a.removeDevice(1, "00000000")
	checkDevices(c, a.array, 2, 3)
	a.checkAll("without the first disk")
	a.checkFirstDiskGone()
	a.checkResizing()
	a.checkNoRoom()
	a.removeDevice(3, "00000000")
	checkDevices(c, a.array, 2)
	a.checkAll("on one of the new disks")
	checkClean(c, a.letter, "on one of the new disks")
	a.dismount()
	c.Detach("b18a2")
	c.Detach("b18a3")
	checkHostFiles(c, a.getAddedImage(2), a.want, "in the end")
}

// checkNoRoom checks that a disk can't be removed while the filesystem is full, and that nothing is
// lost by trying.
func (a *movingArray) checkNoRoom() {
	a.c.Logf("B18: %s", runTool(a.c, "fill", a.letter+`:\fill.bin`))
	a.removeDevice(3, "c000007f") // STATUS_DISK_FULL
	checkDevices(a.c, a.array, 2, 3)
	a.checkAll("after a removal there was no room for")

	script := renderPS(`Remove-Item {{l}}:\fill.bin -ErrorAction Stop; {{flush}}`, a.letter)

	a.c.MustRunPS(script, time.Minute)
	a.addFile("last.bin", 3*mib)
}

func (a *movingArray) addFile(name string, size int) {
	files := image.Files{name: pattern.Bytes(a.c.Seed, uint64(8100+len(a.want)), size)}

	putFiles(a.c, a.letter, files, "")
	maps.Copy(a.want, files.Hash())
}

func (a *movingArray) checkAll(when string) {
	a.remount()
	a.checkFiles(a.want, when)
}

func (a *movingArray) removeDevice(id int, status string) {
	out := runTool(a.c, "rmdev", fmt.Sprintf("%s %d", a.letter, id))
	got := findField(out, `RMDEV status=(\w+)`)

	a.c.Expect(got == status, "B18: removing disk %d ended with %s, not %s", id, got, status)
}

// checkBalances spreads the files over three disks, using balances and removals that are stopped
// halfway.
func (a *movingArray) checkBalances() {
	c := a.c

	runTool(c, "balance", a.letter)
	a.checkAll("after a balance over three disks")

	// balancing the chunks with a usage of up to 100% means balancing all of them
	n, _ := strconv.Atoi(findField(runTool(c, "balusage", a.letter+" 0 100"), `BALUSAGE chunks=(\d+)`))

	c.Expect(n >= 3, "B18: a balance of all chunks by their usage took %d", n)

	c.Logf("B18: %s", runTool(c, "busy", a.letter+" 2"))
	checkDevices(c, a.array, 1, 2, 3)
	a.addFile("busy.bin", 5*mib)
	a.checkAll("after a dismount during a balance")

	// If this is stopped halfway the disk stays, and is used as before.
	c.Logf("B18: %s", runTool(c, "rmdev", a.letter+" 1 stop"))
	checkDevices(c, a.array, 1, 2, 3)
	a.addFile("stopped.bin", 5*mib)
	runTool(c, "balance", a.letter)
	a.checkAll("after a removal that was stopped")
}

// checkFirstDiskGone unplugs the disk that was removed, which neither Windows nor WinBtrfs should
// be using any more.
func (a *movingArray) checkFirstDiskGone() {
	img := a.copyMedium(0)

	defer os.Remove(img)

	for _, at := range []int64{superblockAt, superblock2} {
		magic, err := image.ReadAt(img, at+0x40, 8)

		a.c.Must(err, "reading the removed disk")
		a.c.Expect(string(magic) != "_BHRfS_M", "B18: the removed disk still has a superblock at %d", at)
	}

	a.removeDisk(0)
	a.checkAll("with the first disk unplugged")
}

// checkResizing shrinks and grows a disk after another one has been removed. The driver used to
// mistake it for the one being removed.
func (a *movingArray) checkResizing() {
	for _, resize := range []struct{ to, size int }{
		{to: 160 * mib, size: 160 * mib},
		{to: 0, size: addedDisk}, // the size of the disk
	} {
		out := runTool(a.c, "resize", fmt.Sprintf("%s 2 %d", a.letter, resize.to))
		status := findField(out, `RESIZE status=(\w+)`)

		a.c.Expect(status == "00000000", "B18: resizing disk 2 to %d ended with %s", resize.to, status)

		sizes := checkDevices(a.c, a.array, 2, 3)

		a.c.Expect(sizes[0] == resize.size, "B18: disk 2 has %d bytes, not %d", sizes[0], resize.size)
		a.checkAll("with a disk resized")
	}
}

var deviceRE = regexp.MustCompile(`DEVICE id=(\d+) size=(\d+) max=\d+ disk=\d+ missing=0`)

// checkDevices checks that the filesystem is on these devices, and returns their sizes according to
// the filesystem.
func checkDevices(c *harness.Ctx, a *array, want ...int) []int {
	var ids, sizes []int

	out := runTool(c, "devices", a.letter)

	c.Logf("%s: %s", c.Test.ID, strings.TrimSpace(out))

	for _, found := range deviceRE.FindAllStringSubmatch(out, -1) {
		id, _ := strconv.Atoi(found[1])
		size, _ := strconv.Atoi(found[2])
		ids, sizes = append(ids, id), append(sizes, size)
	}

	c.Expect(slices.Equal(ids, want), "%s: the devices are %v, not %v", c.Test.ID, ids, want)

	return sizes
}
