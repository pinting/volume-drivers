// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"os"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

// testDisk is a disk in the guest with an MBR and one ext4 partition.
type testDisk struct {
	c      *harness.Ctx
	id     string
	what   string // description for messages
	path   string
	number int    // disk number in Windows
	letter string // drive letter of the volume
}

// newDisk creates a disk containing this partition, and deletes the partition's own image.
func newDisk(c *harness.Ctx, id, what string, part partition) *testDisk {
	d := &testDisk{
		c:    c,
		id:   id,
		what: what,
		path: wrapMBR(c, id, part, 512),
	}

	os.Remove(part.image)

	return d
}

// attachDisk does the same as newDisk and then attaches the disk.
func attachDisk(c *harness.Ctx, id, what string, part partition, opts harness.DiskOpts) *testDisk {
	d := newDisk(c, id, what, part)

	d.attach(opts)

	return d
}

func (d *testDisk) attach(opts harness.DiskOpts) {
	d.number = d.c.Attach(d.id, d.path, opts)
	d.letter = waitVolumes(d.c, d.number, 1, d.what)[1].Letter()
}

// find gets the disk number and drive letter again after a restart.
func (d *testDisk) find(when string) {
	d.number = d.c.DiskNumber(d.id)
	d.letter = waitVolumes(d.c, d.number, 1, d.what+" "+when)[1].Letter()
}

// render replaces {{l}} in a script with the volume's drive letter.
func (d *testDisk) render(script string) string {
	return harness.RenderPS(script, map[string]string{"l": d.letter})
}

// runPS runs a script and returns its output, even if it fails.
func (d *testDisk) runPS(script string, timeout time.Duration) string {
	return d.c.RunPS(d.render(script), timeout).Stdout
}

// mustRunPS runs a script and returns its output. The test fails if this isn't successful.
func (d *testDisk) mustRunPS(script string, timeout time.Duration) string {
	return d.c.MustRunPS(d.render(script), timeout)
}

// runTool runs a command of e4test.exe, which has to print ok.
func (d *testDisk) runTool(ok, args string, timeout time.Duration) string {
	return runTool(d.c, ok, d.render(args), timeout)
}

func (d *testDisk) readTree() ext4img.Tree {
	return readGuestTree(d.c, d.letter)
}

// eject safely removes the disk, which has to be a USB one that isn't in use, and unplugs it.
func (d *testDisk) eject() {
	ejectDisk(d.c, d.id)
}

// dismount locks and dismounts the volume, takes the disk offline and unplugs it.
func (d *testDisk) dismount() {
	d.c.Must((ext4fs.Ext4{}).UnmountOwnVolume(d.c.Guest, d.number, d.letter), "unmounting %s (%s:)", d.id, d.letter)
	d.c.Detach(d.id)
}

// pull unplugs the disk without doing anything else first.
func (d *testDisk) pull() {
	pullDisk(d.c, d.id)
}

// extract copies the partition from the disk, which must not be attached.
func (d *testDisk) extract() string {
	return extractPartition(d.c, d.path, d.what)
}

// finish dismounts the volume and checks it on the host. If shown is given it's what Windows saw at
// the end, and the host has to see the same.
func (d *testDisk) finish(shown ext4img.Tree) {
	d.dismount()

	img := d.extract()

	checkClean(d.c, img, d.what)

	if shown != nil {
		checkTree(d.c, d.what+" (host vs Windows)", readHostTree(d.c, img, 512), shown)
	}

	d.remove(img)
}

// finishClean checks the disk on the host after it has been unplugged. The volume must have been
// dismounted normally.
func (d *testDisk) finishClean() {
	checkDisk(d.c, d.path, d.what, true)
	d.remove()
}

// remove deletes the disk and any files created from it. If a test fails we don't get here, so that
// they're kept.
func (d *testDisk) remove(images ...string) {
	for _, path := range append(images, d.path) {
		d.c.DoneWith(path)
	}
}

func ejectDisk(c *harness.Ctx, id string) {
	c.EjectIdle(id)
	pullDisk(c, id)
}

func pullDisk(c *harness.Ctx, id string) {
	c.Detach(id)
	c.Must(c.Guest.WaitDiskGone(vm.GetSerial(id), time.Minute), "unplugging")
}

func wrapMBR(c *harness.Ctx, id string, part partition, sector int) string {
	disk := c.Path(id + ".disk")
	content := []image.Part{{Source: part.image, Size: part.size, MBR: 0x83}}

	os.Remove(disk)

	_, err := image.CreateMBRDisk(disk, content, getDiskSize(part), sector)

	c.Must(err, "creating MBR disk %s", disk)

	return disk
}

func wrapGPT(c *harness.Ctx, id string, parts []partition) string {
	disk := c.Path(id + ".disk")

	os.Remove(disk)

	_, err := image.CreateGPTDisk(disk, listParts(0, parts...), getDiskSize(parts...))

	c.Must(err, "creating GPT disk %s", disk)

	return disk
}

// listParts returns the partitions for an MBR (with this type) or a GPT.
func listParts(mbrType byte, parts ...partition) []image.Part {
	var list []image.Part

	for _, part := range parts {
		list = append(list, image.Part{
			Source: part.image,
			Size:   part.size,
			MBR:    mbrType,
			GPT:    "8300",
		})
	}

	return list
}

func getDiskSize(parts ...partition) int64 {
	total := 4 * image.MiB

	for _, part := range parts {
		total += (part.size+image.MiB-1)/image.MiB*image.MiB + image.MiB
	}

	return total
}
