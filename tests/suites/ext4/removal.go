// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/hostexec"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E15",
		Name:  "ext4-removal",
		Run:   testRemoval,
		Title: "removal: safe removal vetoed while files are open and succeeds when idle; a removal that another volume of the disk refuses brings the closed ones back; surprise removal with open files, mmap and FileSystemWatcher leaks nothing",
	})
}

func testRemoval(c *harness.Ctx) {
	source := prepareSource(c, ext4img.Opts{SmallFiles: 20}, "small-x")
	d := attachDisk(c, "e15", "E15 removal", makePartition(c, "e15", source, 64), harness.DiskOpts{})

	checkSafeRemoval(c, d)
	checkSurpriseRemoval(c, d)
	d.remove()
	checkVetoes(c)
	checkPulledAfterCopy(c)
}

// checkSafeRemoval checks that safely removing a disk is vetoed while a file is open, and works
// once it's closed.
func checkSafeRemoval(c *harness.Ctx, d *testDisk) {
	holder := c.HoldFile(d.letter + `:\big5m`)
	out := c.Eject(d.id)

	c.Expect(strings.Contains(out, "EJECT_VETOED"), "E15: safe removal not vetoed with open file:\n%s", out)
	c.Expect(strings.Contains(d.runPS(`Test-Path {{l}}:\a.txt`, time.Minute), "True"),
		"E15: volume disappeared after vetoed removal")

	c.Guest.Kill(holder)
	d.eject()
	checkDisk(c, d.path, "E15 after safe removal", true)
}

// openAllScript opens a file, maps a view of another one, and watches the volume for changes.
const openAllScript = `
$f = [IO.File]::OpenRead('{{l}}:\big5m')
$w = New-Object IO.FileSystemWatcher '{{l}}:\'
$w.IncludeSubdirectories = $true
$w.EnableRaisingEvents = $true
$m = [IO.MemoryMappedFiles.MemoryMappedFile]::CreateFromFile('{{l}}:\sparse', 'Open', [NullString]::Value, 0, 'Read')
$v = $m.CreateViewAccessor(0, 0, 'Read')
[void]$v.ReadByte(3145728)`

func checkSurpriseRemoval(c *harness.Ctx, d *testDisk) {
	letter := d.letter

	d.attach(harness.DiskOpts{})
	c.Expect(d.letter == letter, "E15: remounted at %s:, want %s:", d.letter, letter)

	holder := c.Hold(d.render(openAllScript))

	d.pull()
	d.runPS(`Get-ChildItem {{l}}:\ -ErrorAction SilentlyContinue | Out-Null
Get-Content {{l}}:\a.txt -ErrorAction SilentlyContinue | Out-Null`, time.Minute)

	c.Guest.Kill(holder)
	checkDisk(c, d.path, "E15 after surprise removal", false)
}

const (
	fatSize = 64 * image.MiB
	fatType = 0x0c
)

// checkVetoes tries to safely remove a disk that also has a FAT volume with an open file. Windows
// cancels this, and the ext4 volume has to carry on working although it had already agreed.
func checkVetoes(c *harness.Ctx) {
	fat := c.Path("e15_fat.img")

	c.Must(image.CreateSparse(fat, fatSize), "creating %s", fat)

	_, err := hostexec.Must(nil, "mkfs.vfat", "-F", "32", "-n", "FATVOL", fat)

	c.Must(err, "mkfs.vfat")

	// Type 0x83 is one of WinExt4's own volumes, and 0x07 is one of Windows' that gets mounted by
	// WinExt4.
	for _, mbrType := range []byte{0x83, 0x07} {
		for _, ext4First := range []bool{true, false} {
			checkVeto(c, fat, mbrType, ext4First)
		}
	}

	os.Remove(fat)
}

func checkVeto(c *harness.Ctx, fat string, mbrType byte, ext4First bool) {
	what := fmt.Sprintf("E15 (type %#x, ext4 first: %v)", mbrType, ext4First)
	d := &testDisk{
		c:    c,
		id:   "e15v",
		what: what,
		path: createSharedDisk(c, fat, mbrType, ext4First),
	}

	// testDisk.attach isn't suitable here, as WinExt4's volume isn't the only one on the disk
	d.number = c.Attach(d.id, d.path, harness.DiskOpts{})
	d.letter = ext4fs.WaitLetter(c.Guest, d.number, time.Minute)

	c.Expect(d.letter != "", "%s: the ext4 partition has no letter:\n%s", what, ext4fs.ReadLog(c.Guest))

	fatLetter := writeToFAT(c, d.number)

	d.mustRunPS(`[IO.File]::WriteAllText('{{l}}:\before.txt', 'before')`, time.Minute)

	holder := c.HoldFile(fatLetter + `:\open.txt`)
	out := c.Eject(d.id)

	c.Expect(strings.Contains(out, "EJECT_VETOED"),
		"%s: the removal wasn't vetoed with a file open on the FAT volume:\n%s", what, out)

	back := wait.Until(30*time.Second, time.Second, func() bool {
		return strings.Contains(d.runPS(`Test-Path {{l}}:\before.txt`, time.Minute), "True")
	})

	log := ext4fs.ReadLog(c.Guest)

	c.Logf("%s: closed for the removal and opened again: %v", what,
		strings.Contains(log, "was cancelled: opening it again"))

	c.Expect(back, "%s: the ext4 volume is gone after a removal the FAT volume vetoed:\n%s", what, log)
	d.mustRunPS(`[IO.File]::WriteAllText('{{l}}:\after.txt', 'after')`, time.Minute)
	c.Guest.Kill(holder)
	d.eject()

	img := d.extract()

	checkClean(c, img, what)

	tree := readHostTree(c, img, 512)

	c.Expect(tree["here"] != nil && tree["before.txt"] != nil && tree["after.txt"] != nil,
		"%s: files are missing", what)

	d.remove(img)
}

// createSharedDisk creates a disk with an ext4 and a FAT partition.
func createSharedDisk(c *harness.Ctx, fat string, mbrType byte, ext4First bool) string {
	disk := c.Path("e15v.disk")
	part := makePartition(c, "e15v", "", 64)

	changeWithDebugfs(c, part.image, "mkdir here")

	parts := []image.Part{
		{Source: part.image, Size: part.size, MBR: mbrType},
		{Source: fat, Size: fatSize, MBR: fatType},
	}

	if !ext4First {
		slices.Reverse(parts)
	}

	os.Remove(disk)

	_, err := image.CreateMBRDisk(disk, parts, 160*image.MiB, 512)

	c.Must(err, "creating %s", disk)
	os.Remove(part.image)

	return disk
}

// writeToFAT waits for the FAT volume on a disk, creates open.txt on it, and returns its drive
// letter.
func writeToFAT(c *harness.Ctx, disk int) string {
	return strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`
for ($i = 0; $i -lt 30; $i++) {
    $l = Get-Partition -DiskNumber %d | Get-Volume | Where-Object FileSystemLabel -eq 'FATVOL' | Where-Object DriveLetter
    if ($l) { break }
    Start-Sleep 1
}
[IO.File]::WriteAllText("$($l.DriveLetter):\open.txt", 'open'); $l.DriveLetter`, disk), 2*time.Minute))
}

const copyScript = `
$v = '{{l}}:'
[IO.File]::WriteAllText("$v\gone.txt", 'gone')
[IO.File]::WriteAllText("$v\before.txt", 'renamed')
Start-Sleep 2
mkdir "$v\copy" | Out-Null
for ($i = 0; $i -lt {{n}}; $i++) { [IO.File]::WriteAllText("$v\copy\f$i.txt", "file $i") }
[IO.File]::Delete("$v\gone.txt")
[IO.Directory]::Move("$v\old", "$v\new")
[IO.File]::Move("$v\before.txt", "$v\after.txt")
Start-Sleep 1`

// checkPulledAfterCopy unplugs a USB disk one second after files on it were copied, renamed and
// deleted. Everything has to be there, as with "quick removal" Windows says that there's no need to
// eject the disk.
func checkPulledAfterCopy(c *harness.Ctx) {
	const files = 300

	part := makePartition(c, "e15q", "", 128)

	changeWithDebugfs(c, part.image, "mkdir old")

	d := attachDisk(c, "e15q", "E15 pulled after a copy", part, harness.DiskOpts{})

	c.MustRunPS(harness.RenderPS(copyScript, map[string]string{"l": d.letter, "n": strconv.Itoa(files)}), 2*time.Minute)
	d.pull()

	img := d.extract()

	repair(c, img, "-p") // replays the journal, as mounting it would do
	checkClean(c, img, d.what)

	tree := readHostTree(c, img, 512)
	missing := 0

	for i := range files {
		if tree[fmt.Sprintf("copy/f%d.txt", i)] == nil {
			missing++
		}
	}

	c.Expect(missing == 0, "E15: %d of %d files copied a second before the disk was pulled are missing", missing, files)

	for name, there := range map[string]bool{
		"gone.txt":   false,
		"before.txt": false,
		"after.txt":  true,
		"old":        false,
		"new":        true,
	} {
		c.Expect((tree[name] != nil) == there,
			"E15: a delete or a rename made a second before the disk was pulled is missing: %s should be there: %v", name, there)
	}

	d.remove(img)
}
