// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	targetfs "volume-drivers.test/internal/targets/fs"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L15",
		Name: "format",
		Run:  testFormat,
		Title: "winluks format over old data, alone and with each file system in the container: files copied to it are " +
			"there after opening it again and on the host, cryptsetup opens it, the neighbours are untouched, and devices " +
			"in use or needed by Windows are refused",
	})
}

// The installed one, as mkext4.exe is next to it.
const winluks = `C:\opt\volume-drivers\winluks\bin\winluks.exe`

const formatPassphrase = "Zwölf Boxkämpfer 12"

type formatCase struct {
	name string
	fs   string // or "" for only a container
	opts harness.DiskOpts
	args string
	size int64
	mbr  byte // type of the partition, or 0 for a GPT with a Linux partition between two others
}

var formatCases = []formatCase{
	{name: "container", size: 64 * MiB},
	{name: "ext4", fs: "ext4", opts: harness.DiskOpts{NVMe: true}, args: "--label Daten", size: 192 * MiB},
	{name: "btrfs", fs: "btrfs", args: "--label Daten --sector-size 4096", size: 320 * MiB},
	{name: "ntfs", fs: "ntfs", args: "--label Daten", size: 128 * MiB, mbr: 0x07},
	{name: "exfat", fs: "exfat", size: 128 * MiB, mbr: 0x07},
	{name: "4Kn", fs: "ext4", opts: harness.DiskOpts{Sector: 4096}, size: 128 * MiB, mbr: 0x83},
}

func runInstalled(c *harness.Ctx, pass, args string) (int, string) {
	return runInstalledAfter(c, "", pass, args)
}

// runInstalledAfter first runs another command in the same logon session.
func runInstalledAfter(c *harness.Ctx, before, pass, args string) (int, string) {
	out := c.MustRunPS(before+`
[Console]::OutputEncoding = $OutputEncoding = New-Object System.Text.UTF8Encoding $false
$out = `+vm.Quote(pass)+` | & `+winluks+` `+args+` 2>&1
$rc = $LASTEXITCODE
$out | ForEach-Object { "$_" }
"RC=$rc"`, 10*time.Minute)

	at := strings.LastIndex(out, "RC=")

	var rc int

	_, err := fmt.Sscanf(out[max(at, 0):], "RC=%d", &rc)

	c.Must(err, "winluks %s: no exit code in %q", args, out)

	return rc, out
}

func mustRefuseFormat(c *harness.Ctx, pass, args string, code int, reason string) {
	rc, out := runInstalled(c, pass, "format "+args)

	c.Expect(rc == code && strings.Contains(out, reason), "winluks format %s: exit code %d, expected %d and %q:\n%s", args, rc, code, reason, out)
}

func testFormat(c *harness.Ctx) {
	for i, f := range formatCases {
		f.check(c, fmt.Sprintf("l15%c", 'a'+i))
	}

	checkMountedBtrfs(c, "partition", 1)
	checkMountedBtrfs(c, "whole disk", 0)
}

// checkMountedBtrfs tries to format below a mounted Btrfs volume. WinBtrfs has its own volumes and
// others can still open and lock the partition or disk.
func checkMountedBtrfs(c *harness.Ctx, what string, part int) {
	const size = 128 * MiB

	id := fmt.Sprintf("l15m%d", part)
	path := c.Path(id + ".disk")

	if part == 0 {
		c.Must(image.CreateSparse(path, size), "creating the disk")
	} else {
		f := formatCase{size: size, mbr: 0x83}
		path, _ = f.createDisk(c, id)
	}

	number := c.Attach(id, path, harness.DiskOpts{})
	letter := strings.TrimSpace(c.MustRunPS(harness.RenderPS(`
$out = mkbtrfs.exe $(if ({{part}}) { 'disk{{disk}}p{{part}}' } else { 'disk{{disk}}' }) --label {{id}} --yes 2>&1 | Out-String

if ($LASTEXITCODE) { throw "mkbtrfs: $out" }

for ($i = 0; $i -lt 60; $i++) {
    $drive = [IO.DriveInfo]::GetDrives() | Where-Object { $_.IsReady -and $_.VolumeLabel -eq '{{id}}' }

    if ($drive) { break }

    Start-Sleep 1
}

if (-not $drive) { throw 'the Btrfs volume has no drive letter' }

[IO.File]::WriteAllText("$($drive.Name)old.txt", 'old')
$drive.Name.Substring(0, 1)`, map[string]string{"disk": fmt.Sprint(number), "part": fmt.Sprint(part), "id": id}), 3*time.Minute))

	device := fmt.Sprintf("disk%d", number)

	if part != 0 {
		device += fmt.Sprintf("p%d", part)
	}

	for target, reason := range map[string]string{device: "in use", letter + ":": "belongs to another driver"} {
		mustRefuseFormat(c, "x", target+" --yes", 4, reason)

		rc, out := c.Run(`cmd /c "C:\opt\volume-drivers\winext4\bin\mkext4.exe `+target+` --yes <nul 2>&1"`, time.Minute)

		c.Expect(rc == 2 && strings.Contains(out, "in use"), "Btrfs on a %s: mkext4 %s: exit code %d:\n%s", what, target, rc, out)
	}

	text := strings.TrimSpace(c.MustRunPS("Get-Content '"+letter+`:\old.txt'`, time.Minute))

	c.Expect(text == "old", "Btrfs on a %s: after refusing to format: %q", what, text)
	c.Logf("Btrfs on a %s: refused %s and %s:", what, device, letter)
	c.Detach(id)
	c.DoneWith(path)
}

// createDisk returns the path of a disk that is full of old data, and the offset of the partition.
func (f formatCase) createDisk(c *harness.Ctx, id string) (string, int64) {
	const near = 16 * MiB

	disk, old := c.Path(id+".disk"), c.Path(id+".old")

	defer os.Remove(old)

	c.Must(os.WriteFile(old, pattern.Bytes(c.Seed, 151, int(f.size)), 0o644), "writing old data")

	if f.mbr != 0 {
		offsets, err := image.CreateMBRDisk(disk, []image.Part{{Source: old, Size: f.size, MBR: f.mbr}}, f.size+4*MiB, max(f.opts.Sector, 512))

		c.Must(err, "creating the disk")

		return disk, offsets[0]
	}

	offsets, err := image.CreateGPTDisk(disk, []image.Part{
		{Source: old, Size: near, GPT: "8300"},
		{Source: old, Size: f.size, GPT: "8300"},
		{Source: old, Size: near, GPT: "8300"},
	}, f.size+2*near+6*MiB)

	c.Must(err, "creating the disk")
	c.Protect("the partition before", disk, offsets[0], near)
	c.Protect("the partition after", disk, offsets[2], near)

	return disk, offsets[1]
}

func (f formatCase) check(c *harness.Ctx, id string) {
	path, offset := f.createDisk(c, id)
	number := c.Attach(id, path, f.opts)
	device := fmt.Sprintf("disk%dp%d", number, 2)

	if f.mbr != 0 {
		device = fmt.Sprintf("disk%dp%d", number, 1)
	}

	if f.fs == "" {
		checkFormatRefused(c, path, number, device)
		checkFormatAsks(c, path, device)
	}

	args := "format " + device + " --yes " + f.args

	if f.fs != "" {
		args += " --fs " + f.fs + " --letter " + c.NextLetter()
	}

	start := time.Now()
	rc, out := runInstalled(c, formatPassphrase, args)

	c.Expect(rc == 0, "%s: winluks %s: exit code %d:\n%s", f.name, args, rc, out)
	c.Logf("%s: %.1f s: %s", f.name, time.Since(start).Seconds(), strings.ReplaceAll(strings.TrimSpace(out), "\r\n", "; "))

	var want image.Tree

	if f.fs != "" {
		letter := args[len(args)-1:]
		want = c.PushTree()

		c.CopyTree(letter, "tree")
		c.Close(letter + ":")
		c.ExpectNoneOpen(f.name + ": after closing")
	}

	c.OpenExpecting(device, "wrong", "", 2)

	opened := c.Open(device, formatPassphrase, "--letter "+c.NextLetter())

	if f.fs != "" {
		c.Expect(maps.Equal(want, c.HashGuestTree(opened.Letter+`:\tree`)), "%s: the files are different after opening it again", f.name)
		mustRefuseFormat(c, formatPassphrase, device+" --yes", 4, "in use")
	}

	c.Close(fmt.Sprint(opened.Volume))
	c.Detach(id)
	f.checkOnHost(c, id, path, offset)
	c.DoneWith(path)
}

// checkOnHost opens the container using cryptsetup, and checks the filesystem in it with the tools of
// Linux.
func (f formatCase) checkOnHost(c *harness.Ctx, id, path string, offset int64) {
	img := c.Path(id + ".luks")

	os.Remove(img)
	c.Must(image.CopyRegion(path, offset, img, 0, f.size, true), "copying the partition")

	defer os.Remove(img)

	container, err := luks.Read(f.name, img, []byte(formatPassphrase))

	c.Must(err, "%s: reading the container with cryptsetup", f.name)

	if strings.Contains(f.args, "4096") || f.opts.Sector == 4096 {
		c.Expect(container.Sector == 4096, "%s: encryption sectors of %d bytes", f.name, container.Sector)
	}

	if f.fs == "" {
		return
	}

	fsys, err := targetfs.Lookup(f.fs)

	c.Must(err, "file system")

	plain := c.Decrypt(container)

	defer os.Remove(plain)

	ok, out, err := fsys.Check(plain)

	c.Must(err, "%s: checking on the host", f.name)
	c.Expect(ok, "%s: the host found problems:\n%s", f.name, out)
}

func checkFormatAsks(c *harness.Ctx, path, device string) {
	key := c.Path("l15.key")
	before, err := image.HashFile(path)

	c.Must(err, "hashing")
	c.Must(os.WriteFile(key, []byte("a key"), 0o644), "writing the key file")
	c.Push(key)

	c.ExpectAsking(winluks, "format "+device+" --key-file "+c.Tool("l15.key"), func() {
		after, err := image.HashFile(path)

		c.Must(err, "hashing")
		c.Expect(before == after, "winluks format has changed a disk without a YES")
	})
}

func checkFormatRefused(c *harness.Ctx, path string, number int, device string) {
	before, err := image.HashFile(path)

	c.Must(err, "hashing")

	mustRefuseFormat(c, "x", "C: --yes", 4, "Windows needs this volume")
	mustRefuseFormat(c, "x", "disk0 --yes", 4, "has partitions")
	mustRefuseFormat(c, "x", fmt.Sprintf("disk%d --yes", number), 4, "has partitions")
	mustRefuseFormat(c, "x", device, 5, "use --yes")
	mustRefuseFormat(c, "", device+" --yes", 5, "can't be empty")
	mustRefuseFormat(c, "x", device+" --yes --fs ext4 --label seventeen-bytes--", 5, "16 bytes")
	mustRefuseFormat(c, "x", device+" --yes --fs fat32 --label twelve-chars", 5, "11 characters")
	mustRefuseFormat(c, "x", device+" --yes --fs ext4 --letter C", 5, "already in use")

	// letters made by subst only exist in the session that made them
	rc, out := runInstalledAfter(c, `subst.exe Q: C:\Windows`, "x", "format "+device+" --yes --fs ext4 --letter Q")

	c.Expect(rc == 5 && strings.Contains(out, "Q: is already in use"), "winluks format to a letter made by subst: exit code %d:\n%s", rc, out)
	mustRefuseFormat(c, "x", device+" --yes --fs reiserfs", 1, "usage")

	after, err := image.HashFile(path)

	c.Must(err, "hashing")
	c.Expect(before == after, "winluks format has changed a disk that it refused")
}
