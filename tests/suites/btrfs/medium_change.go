// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:         "B12",
		Name:       "btrfs-card-swap",
		OnlyEnc:    "none",
		OnlyEncWhy: "WinLUKS refuses containers on removable media",
		Run:        testCardSwap,
		Title: "the card in a reader is swapped for another while it's mounted: nothing of the first one's reaches the second, " +
			"the second one's files are the ones that show, and both stay consistent; one that is only looked at again loses nothing",
	})
}

// testCardSwap swaps cards twice. The first time the volume is accessed immediately afterwards,
// which makes the driver check the medium. The second time nobody accesses it before the next
// commit, which happens within 30 s.
func testCardSwap(c *harness.Ctx) {
	checkSameCard(c)
	checkSwap(c, "looked at at once", 0)
	checkSwap(c, "left alone", 45*time.Second)
}

func createCardFiles(c *harness.Ctx, number int) image.Files {
	return image.Files{
		fmt.Sprintf("only%d.txt", number): []byte("card"),
		"big.bin":                         pattern.Bytes(c.Seed+uint64(number), 7300, 5*mib),
	}
}

func checkSwap(c *harness.Ctx, what string, quiet time.Duration) {
	first := c.NewVolume(harness.VolumeSpec{
		ID:        "b12",
		Size:      400 * mib,
		HostFiles: createCardFiles(c, 0),
		Removable: true,
	})

	second, err := c.Enc.PrepareDisk(enc.DiskRequest{
		WorkDir:    c.Work,
		Name:       "B12_second",
		Size:       400 * mib,
		DiskSector: 512,
		Label:      "SECOND",
		HostMade:   true,
		HostFiles:  createCardFiles(c, 1),
		FS:         c.FS,
	})

	c.Must(err, "preparing the second card")

	script := renderPS(`[IO.File]::WriteAllText('{{l}}:\kept.txt', 'kept'); {{flush}}`, first.Letter)

	c.MustRunPS(script, time.Minute)

	list := swapCard(c, first, second.Image, quiet)

	c.Expect(strings.Contains(list, "only1") && !strings.Contains(list, "only0"),
		"B12, %s: the second card's files don't show:\n%s", what, list)

	checkCard(c, first.Prepared, 0, what)
	checkCard(c, second, 1, what)
}

// swapCard replaces the card while there's an open handle, along with data and metadata that hasn't
// been flushed. It returns the directory listing in Windows after this.
func swapCard(c *harness.Ctx, v *harness.Volume, second string, quiet time.Duration) string {
	holder := c.HoldFile(v.Path("big.bin"))

	c.MustRunPS(renderPS(`[IO.File]::WriteAllBytes('{{l}}:\later.bin', (New-Object byte[] 3000000))
mkdir {{l}}:\late | Out-Null`, v.Letter), time.Minute)

	c.Must(c.VM.ChangeMedium("b12", second), "swapping the card")
	time.Sleep(quiet)

	var list string

	wait.Until(time.Minute, 3*time.Second, func() bool {
		list = c.RunPS(renderPS(`cmd /c dir /b {{l}}:\ 2>&1 | Out-String`, v.Letter), time.Minute).Stdout

		return strings.Contains(list, "only1")
	})

	c.Guest.Kill(holder)
	unplugCard(c, v)

	return list
}

// unplugCard dismounts the volume first. Unmount can't be used for this, as removable media can't
// be taken offline.
func unplugCard(c *harness.Ctx, v *harness.Volume) {
	c.RunPS(renderPS(`fsutil volume dismount {{l}}: 2>&1 | Out-String`, v.Letter), time.Minute)
	v.Unplug()
}

// checkCard checks that a card only has its own files.
func checkCard(c *harness.Ctx, disk *enc.PreparedDisk, number int, what string) {
	what = fmt.Sprintf("B12, %s: card %d", what, number)
	img := c.Path(fmt.Sprintf("B12_%d_fs.img", number))

	c.Must(c.Enc.ExtractFS(disk, img, false), "extracting card %d", number)
	c.HostCheckFS(img, what)

	tree := c.HostReadFS(img)
	own, other := tree[fmt.Sprintf("only%d.txt", number)], tree[fmt.Sprintf("only%d.txt", 1-number)]

	c.Expect(own != "" && other == "", "%s has the other's files", what)
	c.Expect((tree["kept.txt"] != "") == (number == 0), "%s: kept.txt is on the wrong card", what)
	c.DoneWith(img)
	c.DoneWith(disk.Image)
}

// checkSameCard makes the disk report that its medium has to be verified while files are being
// written. Windows' disk driver does this if a request to a USB stick has timed out, or after
// sleep. The volume has to stay writable and mustn't lose anything.
func checkSameCard(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{
		ID:        "b12s",
		Size:      1 << 30,
		Removable: true,
		HostFiles: image.Files{"a.txt": []byte("a")},
	})

	fs.LoadVerifyFilter(c, v.Disk)
	checkVerifiedCard(c, v)

	script := renderPS(`[IO.File]::WriteAllText('{{l}}:\kept.txt', 'kept'); {{flush}}`, v.Letter)

	c.MustRunPS(script, time.Minute)
	unplugCard(c, v)
	v.HostCheck()

	img := v.ExtractImage()

	c.Expect(c.HostReadFS(img)["kept.txt"] != "", "B12: kept.txt is missing on the card that was only looked at again")
	c.DoneWith(img)
	v.Done()
}

func checkVerifiedCard(c *harness.Ctx, v *harness.Volume) {
	out := c.Tool("b12_fsx.txt")
	writer := c.Spawn(fmt.Sprintf("%s fsx %s %d 1000000 8388608 %s",
		c.Tool("fsx.exe"), v.Path("fsx.bin"), c.Seed, c.Tool("b12_model.bin")), out)

	time.Sleep(4 * time.Second)

	for i := range 12 {
		fs.RequestVerify(c, "same")
		// some of these happen during a commit
		c.RunPS(renderPS(`try { {{flush}} } catch { }`, v.Letter), time.Minute)
		time.Sleep(time.Second)
		c.Expect(c.Guest.Alive(writer), "B12: fsx stopped (medium check %d): %s", i, fs.FindVerdict(c.ReadText(out)))
	}

	c.Guest.Kill(writer)
}
