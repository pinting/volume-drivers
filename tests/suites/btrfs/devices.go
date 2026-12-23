// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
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

func devices(c *harness.Ctx) {
	dumps := c.Bugchecks()
	a := newArray(c, "b18", "single", 1)
	want := image.Tree{}
	add := func(name string, size int) {
		data := pattern.Bytes(c.Seed, uint64(8100+len(want)), size)
		local := c.Path(name)
		c.Must(os.WriteFile(local, data, 0o644), "writing")
		defer os.Remove(local)
		c.Must(c.G.Push(a.letter+`:\`, local), "pushing a file")
		want[name] = image.BytesSHA256(data)
	}
	expect := func(when string) {
		a.forget()
		a.expect(want, when)
	}
	for i := range 6 {
		add(fmt.Sprintf("old%d.bin", i), 20*mib+i*1001)
	}

	const added = 384 * mib
	disk := func(i int) string { return c.Path(fmt.Sprintf("b18_added%d.img", i)) }
	for i := 2; i <= 3; i++ {
		c.Must(image.Sparse(disk(i), added), "making a disk")
		btrtest(c, "adddev", fmt.Sprintf("%s %d", a.letter, c.Attach(fmt.Sprintf("b18a%d", i), disk(i), harness.DiskOpts{})))
	}
	deviceIDs(c, a, 1, 2, 3)
	for i := range 3 {
		add(fmt.Sprintf("new%d.bin", i), 15*mib+i*1001)
	}
	btrtest(c, "balance", a.letter)
	expect("after a balance over three disks")

	// a balance of the chunks that are up to 100% full is one of all of them
	out := btrtest(c, "balusage", a.letter+" 0 100")
	n, _ := strconv.Atoi(field(out, `BALUSAGE chunks=(\d+)`))
	c.Expect(n >= 3, "B18: a balance of all chunks by their usage took %d", n)

	c.Logf("B18: %s", strings.TrimSpace(btrtest(c, "busy", a.letter+" 2")))
	deviceIDs(c, a, 1, 2, 3)
	add("busy.bin", 5*mib)
	expect("after a dismount during a balance")

	// stopped half way, the disk stays, and is used as before
	c.Logf("B18: %s", strings.TrimSpace(btrtest(c, "rmdev", a.letter+" 1 stop")))
	deviceIDs(c, a, 1, 2, 3)
	add("stopped.bin", 5*mib)
	btrtest(c, "balance", a.letter)
	expect("after a removal that was stopped")

	remove := func(id int, status string) {
		got := field(btrtest(c, "rmdev", fmt.Sprintf("%s %d", a.letter, id)), `RMDEV status=(\w+)`)
		c.Expect(got == status, "B18: removing disk %d ended with %s, not %s", id, got, status)
	}
	remove(1, "00000000")
	deviceIDs(c, a, 2, 3)
	expect("without the first disk")
	c.Detach(a.disk(0)) // Windows and WinBtrfs have nothing to do with it any more
	a.disks[0].Stop()
	old, err := os.Open(a.images[0])
	c.Must(err, "opening the removed disk")
	for _, off := range []int64{partOf + 64<<10, partOf + 64*mib} {
		magic := make([]byte, 8)
		_, err := old.ReadAt(magic, off+0x40)
		c.Must(err, "reading the removed disk")
		c.Expect(string(magic) != "_BHRfS_M", "B18: the removed disk still has a superblock at %d", off)
	}
	old.Close()
	c.Must(os.Remove(a.images[0]), "removing an image")
	expect("with the first disk unplugged")

	// shrinking and growing, after a removal: this once took the disk for the one to be removed
	resize := func(id, size int) {
		got := field(btrtest(c, "resize", fmt.Sprintf("%s %d %d", a.letter, id, size)), `RESIZE status=(\w+)`)
		c.Expect(got == "00000000", "B18: resizing disk %d to %d ended with %s", id, size, got)
	}
	resize(2, 160*mib)
	sizes := deviceIDs(c, a, 2, 3)
	c.Expect(sizes[0] == 160*mib, "B18: disk 2 has %d bytes after shrinking", sizes[0])
	expect("with a disk shrunk")
	resize(2, 0)
	sizes = deviceIDs(c, a, 2, 3)
	c.Expect(sizes[0] == added, "B18: disk 2 has %d bytes after growing", sizes[0])

	// full: no disk can go, and nothing gets lost
	c.Logf("B18: %s", strings.TrimSpace(btrtest(c, "fill", a.letter+`:\fill.bin`)))
	remove(3, "c000007f") // STATUS_DISK_FULL
	deviceIDs(c, a, 2, 3)
	expect("after a removal there was no room for")
	c.PS(fmt.Sprintf(`Remove-Item %s:\fill.bin; Write-VolumeCache %[1]s`, a.letter), time.Minute)
	add("last.bin", 3*mib)

	remove(3, "00000000")
	deviceIDs(c, a, 2)
	expect("on one of the new disks")
	out = btrtest(c, "scrub", a.letter)
	c.Expect(strings.Contains(out, "SCRUB errors=0 "), "B18: scrub: %s", out)
	a.dismount()
	c.Detach("b18a2")
	c.Detach("b18a3")
	c.HostCheckFS(disk(2), "B18")
	got := c.HostReadFS(disk(2))
	for n, h := range want {
		c.Expect(got[n] == h, "B18: Linux finds %s as %q, not %s", n, got[n], h)
	}
	c.ExpectNoNewBugchecks(dumps)
}

func field(out, pattern string) string {
	if m := regexp.MustCompile(pattern).FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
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
