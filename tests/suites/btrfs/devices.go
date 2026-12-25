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
	harness.Register(harness.Test{
		ID:      "B18",
		Name:    "btrfs-devices",
		OnlyFS:  "btrfs",
		OnlyEnc: "none",
		Run:     devices,
		Title: "a file system moves to other disks: disks are added and removed, which is also stopped half way or refused for want of " +
			"room, one is shrunk and grown; the files stay, and in the end Linux finds the file system whole on one of the new disks",
	})
}

// movingArray is the file system that moves, and what is on it.
type movingArray struct {
	*array
	want image.Tree
}

const addedDisk = 384 * mib // the size of the disks that are added

// added is the image of the disk that is added as device i.
func (a *array) added(i int) string {
	return a.c.Path(fmt.Sprintf("%s_added%d.img", a.id, i))
}

// plugIn attaches a new, empty disk to be added as device i, and returns Windows' number of it.
func (a *array) plugIn(i int) int {
	a.c.Must(image.CreateSparse(a.added(i), addedDisk), "making a disk")

	return a.c.Attach(fmt.Sprintf("%sa%d", a.id, i), a.added(i), harness.DiskOpts{})
}

func devices(c *harness.Ctx) {
	a := &movingArray{array: newArray(c, "b18", "single", 1), want: image.Tree{}}

	for i := range 6 {
		a.add(fmt.Sprintf("old%d.bin", i), 20*mib+i*1001)
	}

	for i := 2; i <= 3; i++ {
		btrtest(c, "adddev", fmt.Sprintf("%s %d", a.letter, a.plugIn(i)))
	}

	deviceIDs(c, a.array, 1, 2, 3)

	for i := range 3 {
		a.add(fmt.Sprintf("new%d.bin", i), 15*mib+i*1001)
	}

	a.balanced()

	a.removeDevice(1, "00000000")
	deviceIDs(c, a.array, 2, 3)
	a.whole("without the first disk")
	a.firstDiskGone()
	a.resized()

	// full: no disk can go, and nothing gets lost
	c.Logf("B18: %s", btrtest(c, "fill", a.letter+`:\fill.bin`))
	a.removeDevice(3, "c000007f") // STATUS_DISK_FULL
	deviceIDs(c, a.array, 2, 3)
	a.whole("after a removal there was no room for")
	c.MustRunPS(fmt.Sprintf(`Remove-Item %s:\fill.bin -ErrorAction Stop; Write-VolumeCache %[1]s`, a.letter), time.Minute)
	a.add("last.bin", 3*mib)

	a.removeDevice(3, "00000000")
	deviceIDs(c, a.array, 2)
	a.whole("on one of the new disks")
	expectClean(c, a.letter, "on one of the new disks")
	a.dismount()
	c.Detach("b18a2")
	c.Detach("b18a3")
	expectHostFiles(c, a.added(2), a.want, "in the end")
}

func (a *movingArray) add(name string, size int) {
	files := image.Files{name: pattern.Bytes(a.c.Seed, uint64(8100+len(a.want)), size)}

	putFiles(a.c, a.letter, files, "")
	maps.Copy(a.want, files.Hash())
}

func (a *movingArray) whole(when string) {
	a.forget()
	a.expect(a.want, when)
}

func (a *movingArray) removeDevice(id int, status string) {
	got := field(btrtest(a.c, "rmdev", fmt.Sprintf("%s %d", a.letter, id)), `RMDEV status=(\w+)`)

	a.c.Expect(got == status, "B18: removing disk %d ended with %s, not %s", id, got, status)
}

// balanced spreads the files over three disks, with balances and removals that are stopped half way.
func (a *movingArray) balanced() {
	c := a.c

	btrtest(c, "balance", a.letter)
	a.whole("after a balance over three disks")

	// a balance of the chunks that are up to 100% full is one of all of them
	n, _ := strconv.Atoi(field(btrtest(c, "balusage", a.letter+" 0 100"), `BALUSAGE chunks=(\d+)`))

	c.Expect(n >= 3, "B18: a balance of all chunks by their usage took %d", n)

	c.Logf("B18: %s", btrtest(c, "busy", a.letter+" 2"))
	deviceIDs(c, a.array, 1, 2, 3)
	a.add("busy.bin", 5*mib)
	a.whole("after a dismount during a balance")

	// stopped half way, the disk stays, and is used as before
	c.Logf("B18: %s", btrtest(c, "rmdev", a.letter+" 1 stop"))
	deviceIDs(c, a.array, 1, 2, 3)
	a.add("stopped.bin", 5*mib)
	btrtest(c, "balance", a.letter)
	a.whole("after a removal that was stopped")
}

// firstDiskGone unplugs the removed disk: Windows and WinBtrfs have nothing to do with it any more.
func (a *movingArray) firstDiskGone() {
	img := a.medium(0)

	defer os.Remove(img)

	for _, at := range []int64{superblockAt, superblock2} {
		magic, err := image.ReadAt(img, at+0x40, 8)

		a.c.Must(err, "reading the removed disk")
		a.c.Expect(string(magic) != "_BHRfS_M", "B18: the removed disk still has a superblock at %d", at)
	}

	a.remove(0)
	a.whole("with the first disk unplugged")
}

// resized shrinks and grows a disk after a removal: this once took the disk for the one to be removed.
func (a *movingArray) resized() {
	for _, r := range []struct{ to, size int }{{160 * mib, 160 * mib}, {0, addedDisk}} {
		got := field(btrtest(a.c, "resize", fmt.Sprintf("%s 2 %d", a.letter, r.to)), `RESIZE status=(\w+)`)

		a.c.Expect(got == "00000000", "B18: resizing disk 2 to %d ended with %s", r.to, got)

		sizes := deviceIDs(a.c, a.array, 2, 3)

		a.c.Expect(sizes[0] == r.size, "B18: disk 2 has %d bytes, not %d", sizes[0], r.size)
		a.whole("with a disk resized")
	}
}

// deviceIDs expects the file system to be on these devices, and returns how big it takes them to be.
func deviceIDs(c *harness.Ctx, a *array, want ...int) (sizes []int) {
	out := btrtest(c, "devices", a.letter)

	c.Logf("%s: %s", c.Test.ID, strings.TrimSpace(out))

	var ids []int

	for _, m := range regexp.MustCompile(`DEVICE id=(\d+) size=(\d+) max=\d+ disk=\d+ missing=0`).FindAllStringSubmatch(out, -1) {
		id, _ := strconv.Atoi(m[1])
		size, _ := strconv.Atoi(m[2])
		ids, sizes = append(ids, id), append(sizes, size)
	}

	c.Expect(slices.Equal(ids, want), "%s: the devices are %v, not %v", c.Test.ID, ids, want)

	return
}
