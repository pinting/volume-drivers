// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
)

func init() {
	register(harness.Test{
		ID:   "E25",
		Name: "format",
		Run:  testFormat,
		Title: "mkext4 on a Linux partition between others, a basic data partition and a disk without partitions, all full " +
			"of old data: the volumes get drive letters and pass e2fsck, the neighbours are untouched, and devices " +
			"that are in use or needed by Windows are refused",
	})
}

// This is where the installer puts it.
const mkext4 = `C:\opt\volume-drivers\winext4\bin\mkext4.exe`

// formatTarget is a disk full of old data, with something on it to be formatted.
type formatTarget struct {
	id     string
	name   string
	opts   harness.DiskOpts
	part   int   // number of the partition, or 0 for the whole disk
	offset int64 // of the partition
	size   int64
	label  string
	args   string
	disk   *testDisk
}

func (t *formatTarget) device() string {
	if t.part == 0 {
		return fmt.Sprintf("disk%d", t.disk.number)
	}

	return fmt.Sprintf("disk%dp%d", t.disk.number, t.part)
}

func testFormat(c *harness.Ctx) {
	targets := []*formatTarget{
		{id: "e25a", name: "Linux partition", opts: harness.DiskOpts{NVMe: true}, part: 2, size: 160 << 20, label: "Straße", args: "--ea-inode"},
		{id: "e25b", name: "basic data partition", part: 1, size: 96 << 20, label: "sixteen bytes ok"},
		{id: "e25c", name: "whole disk", size: 64 << 20},
	}

	for _, target := range targets {
		target.createDisk(c)
		target.disk.number = c.Attach(target.id, target.disk.path, target.opts)
	}

	checkFormatRefused(c, targets[0])

	for _, target := range targets {
		target.check(c)
	}
}

// createDisk fills a disk with random data. The Linux partition is between two others.
func (t *formatTarget) createDisk(c *harness.Ctx) {
	t.disk = &testDisk{c: c, id: t.id, what: "E25 " + t.name, path: c.Path(t.id + ".disk")}
	old := partition{name: t.id, image: c.Path(t.id + ".old"), size: t.size}
	near := partition{name: "near", image: c.Path(t.id + ".near"), size: 16 << 20}

	c.Must(os.WriteFile(old.image, pattern.Bytes(c.Seed, 251, int(old.size)), 0o644), "writing old data")
	c.Must(os.WriteFile(near.image, pattern.Bytes(c.Seed, 252, int(near.size)), 0o644), "writing old data")

	var (
		offsets []int64
		err     error
	)

	switch t.part {
	case 0:
		err = os.Rename(old.image, t.disk.path)
		offsets = []int64{0}
	case 1:
		offsets, err = image.CreateMBRDisk(t.disk.path, listParts(0x07, old), getDiskSize(old), 512)
	default:
		offsets, err = image.CreateGPTDisk(t.disk.path, listParts(0, near, old, near), getDiskSize(near, old, near))
	}

	c.Must(err, "creating the disk for %s", t.name)

	if t.part == 2 {
		c.Protect("the partition before", t.disk.path, offsets[0], near.size)
		c.Protect("the partition after", t.disk.path, offsets[2], near.size)
	}

	t.offset = offsets[max(t.part, 1)-1]

	os.Remove(old.image)
	os.Remove(near.image)
}

func runMkext4(c *harness.Ctx, args string) (int, string) {
	return c.Run(`cmd /c "`+mkext4+` `+args+` <nul 2>&1"`, 5*time.Minute)
}

func mustRefuse(c *harness.Ctx, args string, code int, reason string) {
	rc, out := runMkext4(c, args)

	c.Expect(rc == code && strings.Contains(out, reason), "E25: mkext4 %s: exit code %d, expected %d and %q:\n%s", args, rc, code, reason, out)
}

// checkFormatRefused tries what mkext4 has to refuse, after which nothing may have changed.
func checkFormatRefused(c *harness.Ctx, target *formatTarget) {
	path := target.disk.path
	before, err := image.HashFile(path)

	c.Must(err, "hashing")

	mustRefuse(c, "C: --yes", 2, "Windows needs this volume")
	mustRefuse(c, "disk0p1 --yes", 2, "mkext4: ")
	mustRefuse(c, "disk0 --yes", 2, "has partitions")
	mustRefuse(c, fmt.Sprintf("disk%d --yes", target.disk.number), 2, "has partitions")
	mustRefuse(c, fmt.Sprintf("disk%dp9 --yes", target.disk.number), 2, "can't be opened")
	mustRefuse(c, target.device(), 2, "use --yes")
	mustRefuse(c, target.device()+" --yes --label seventeen-bytes--", 1, "16 bytes")
	mustRefuse(c, target.device()+" --yes --force", 1, "usage:")
	mustRefuse(c, "nothing --yes", 1, "no device")

	after, err := image.HashFile(path)

	c.Must(err, "hashing")
	c.Expect(before == after, "E25: mkext4 has changed a disk that it refused")
}

func (t *formatTarget) format(c *harness.Ctx, device, label string) {
	args := device + " --yes " + t.args

	if label != "" {
		args += " --label " + vm.Quote(label)
	}

	rc, out := c.Run("& "+mkext4+" "+args+" 2>&1", 5*time.Minute)

	c.Expect(rc == 0 && strings.Contains(out, "Created an ext4 volume"), "E25 %s: mkext4 %s: exit code %d:\n%s", t.name, args, rc, out)
	c.Logf("%s: %s", t.name, strings.TrimSpace(out))

	t.disk.letter = waitVolumes(c, t.disk.number, 1, t.disk.what)[t.part].Letter()

	got := strings.TrimSpace(c.MustRunPS(`[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
(New-Object IO.DriveInfo '`+t.disk.letter+`').VolumeLabel`, time.Minute))

	c.Expect(got == label, "E25 %s: the label is %q, expected %q", t.name, got, label)

	left := strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`(Get-ChildItem -Force '%s:\' | Where-Object Name -notin 'lost+found', 'System Volume Information', '$RECYCLE.BIN').Name`, t.disk.letter), time.Minute))

	c.Expect(left == "", "E25 %s: a new volume has files: %s", t.name, left)
}

func (t *formatTarget) check(c *harness.Ctx) {
	t.format(c, t.device(), "Before")
	t.disk.mustRunPS(`Set-Content '{{l}}:\old.txt' 'old'`, time.Minute)
	t.checkInUse(c)

	if t.part == 1 {
		c.ExpectAsking(mkext4, t.disk.letter+": --label Asked", func() {
			text := strings.TrimSpace(t.disk.mustRunPS(`Get-Content '{{l}}:\old.txt'`, time.Minute))

			c.Expect(text == "old", "E25: mkext4 has changed a volume without a YES: %q", text)
		})

		t.disk.letter = waitVolumes(c, t.disk.number, 1, t.disk.what)[t.part].Letter()
	}

	// by drive letter this also works if WinExt4 has the partition for itself
	t.format(c, t.disk.letter+":", t.label)

	want := c.PushTree()

	c.CopyTree(t.disk.letter, "tree")
	t.disk.mustRunPS(`$b = New-Object byte[] 40000
for ($i = 0; $i -lt 1500; $i++) { [IO.File]::WriteAllBytes("{{l}}:\tree\small$i", $b[0..($i % 5000)]) }
$f = [IO.File]::Create('{{l}}:\tree\big')
for ($i = 0; $i -lt 600; $i++) { $f.Write($b, 0, $b.Length) }
$f.Close()
Remove-Item '{{l}}:\tree\small*', '{{l}}:\tree\big'`, 5*time.Minute)

	if t.args != "" {
		// a stream over 4 KB only fits thanks to ea_inode
		t.disk.mustRunPS(`Set-Content '{{l}}:\streams.txt' -Stream big -Value ('x' * 30000)`, time.Minute)
	}

	got := c.HashGuestTree(t.disk.letter + `:\tree`)

	c.Expect(maps.Equal(want, got), "E25 %s: files read back differently", t.name)

	if t.part == 0 {
		t.disk.eject() // WinExt4 keeps such a volume while the disk is offline
	} else {
		t.disk.dismount()
	}

	t.checkOnHost(c)
	t.disk.remove()
}

func (t *formatTarget) checkInUse(c *harness.Ctx) {
	holder := c.HoldFile(t.disk.letter + `:\old.txt`)

	mustRefuse(c, t.disk.letter+": --yes", 2, "it is in use")
	c.Guest.Kill(holder)
	c.Must(c.Guest.WaitExit(holder, time.Minute), "waiting for the program to end")

	if t.part != 1 {
		// WinExt4 has these to itself
		mustRefuse(c, t.device()+" --yes", 2, "it is in use")
	}

	text := strings.TrimSpace(t.disk.mustRunPS(`Get-Content '{{l}}:\old.txt'`, time.Minute))

	c.Expect(text == "old", "E25 %s: after refusing to format: %q", t.name, text)
}

func (t *formatTarget) checkOnHost(c *harness.Ctx) {
	img := c.Path(t.id + ".img")

	os.Remove(img)
	c.Must(image.CopyRegion(t.disk.path, t.offset, img, 0, t.size, true), "copying the partition")

	defer os.Remove(img)

	checkClean(c, img, t.disk.what)
	checkDismounted(c, img, t.disk.what)

	files, err := (ext4fs.Ext4{}).ReadFiles(img, c.Work)

	c.Must(err, "reading the files on the host")
	c.Expect(len(files) > 0, "%s: no files on the host", t.disk.what)

	// Linux' tools can also change the size of such a volume. resize2fs wants a check that is newer than the
	// last time it was mounted.
	repair(c, img, "-fy")
	c.Must(os.Truncate(img, t.size+64<<20), "enlarging the image")

	result, err := hostexec.Run(nil, 0, "resize2fs", img)

	c.Must(err, "resize2fs")
	c.Expect(result.Code == 0, "%s: resize2fs:\n%s", t.disk.what, report.Tail(result.Output(), 2000))
	checkClean(c, img, t.disk.what+" after resize2fs")
}
