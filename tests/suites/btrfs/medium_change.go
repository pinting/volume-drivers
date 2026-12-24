// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/enc"
	"volume-drivers.test/suites/fs"
)

func init() {
	harness.Register(harness.Test{
		ID:         "B12",
		Name:       "btrfs-card-swap",
		OnlyFS:     "btrfs",
		OnlyEnc:    "none",
		OnlyEncWhy: "WinLUKS refuses containers on removable media",
		Run:        cardSwap,
		Title: "the card in a reader is swapped for another while it's mounted: nothing of the first one's reaches the second, " +
			"the second one's files are the ones that show, and both stay consistent; one that is only looked at again loses nothing",
	})
}

// Once with somebody who looks at the volume at once, which has the driver check the medium; once
// with nobody who does before the commit that is due within 30 s.
func cardSwap(c *harness.Ctx) {
	sameCard(c)
	swapCards(c, "looked at at once", 0)
	swapCards(c, "left alone", 45*time.Second)
}

func swapCards(c *harness.Ctx, what string, quiet time.Duration) {
	files := func(i int) image.Files {
		return image.Files{fmt.Sprintf("only%d.txt", i): []byte("card"), "big.bin": pattern.Bytes(c.Seed+uint64(i), 7300, 5*mib)}
	}
	first := c.NewVolume(harness.VolumeSpec{ID: "b12", Size: 400 * mib, HostFiles: files(0), Removable: true})
	second, err := c.Enc.PrepareDisk(enc.DiskRequest{WorkDir: c.Work, Name: "B12_second", Size: 400 * mib, DiskSector: 512,
		Label: "SECOND", HostMade: true, HostFiles: files(1), FS: c.FS})
	c.Must(err, "preparing the second card")

	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\kept.txt', 'kept'); Write-VolumeCache %[1]s`, first.Letter), time.Minute)
	// a handle that stays open over the swap, and data and metadata nobody flushed
	holder := c.Spawn(fmt.Sprintf(`powershell -NoProfile -Command "$f = [IO.File]::Open('%s', 'Open', 'Read', 'ReadWrite'); Start-Sleep 600"`,
		first.Path("big.bin")), c.Tool("b12_holder.txt"))
	time.Sleep(3 * time.Second)
	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllBytes('%[1]s:\later.bin', (New-Object byte[] 3000000)); mkdir %[1]s:\late | Out-Null`, first.Letter), time.Minute)
	c.Must(c.VM.ChangeMedium("b12", second.Image), "swapping the card")
	time.Sleep(quiet)

	var list string
	for i := 0; i < 20 && !strings.Contains(list, "only1"); i++ {
		time.Sleep(3 * time.Second)
		list = c.PS(fmt.Sprintf(`cmd /c dir /b %s:\ 2>&1 | Out-String`, first.Letter), time.Minute).Stdout
	}
	c.G.Kill(holder)
	// (removable media can't be taken offline, as Unmount does)
	c.PS(fmt.Sprintf(`fsutil volume dismount %s: 2>&1 | Out-String`, first.Letter), time.Minute)
	first.Unplug()
	c.Expect(strings.Contains(list, "only1") && !strings.Contains(list, "only0"), "B12, %s: the second card's files don't show:\n%s", what, list)

	for i, disk := range []*enc.PreparedDisk{first.Prepared, second} {
		img := c.Path(fmt.Sprintf("B12_%d_fs.img", i))
		c.Must(c.Enc.ExtractFS(disk, img, false), "extracting card %d", i)
		c.HostCheckFS(img, fmt.Sprintf("B12, %s: card %d", what, i))
		tree := c.HostReadFS(img)
		c.Expect(tree[fmt.Sprintf("only%d.txt", i)] != "" && tree[fmt.Sprintf("only%d.txt", 1-i)] == "", "B12, %s: card %d has the other's files", what, i)
		c.Expect((tree["kept.txt"] != "") == (i == 0), "B12, %s: kept.txt is on the wrong card (%d)", what, i)
		c.DoneWith(img)
	}
	c.DoneWith(first.Image)
	c.DoneWith(second.Image)
}

// sameCard has the disk want its medium verified under writes, as Windows' disk driver does after a
// request to a USB stick timed out, or after a sleep: the volume stays writable, and loses nothing.
func sameCard(c *harness.Ctx) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b12s", Size: 1 << 30, Removable: true, HostFiles: image.Files{"a.txt": []byte("a")}})
	fs.LoadVerifydisk(c, v.Disk)

	out := c.Tool("b12_fsx.txt")
	writer := c.Spawn(fmt.Sprintf("%s fsx %s %d 1000000 8388608 %s", c.Tool("fsx.exe"), v.Path("fsx.bin"), c.Seed, c.Tool("b12_model.bin")), out)
	time.Sleep(4 * time.Second)
	for i := 0; i < 12; i++ {
		fs.VerifyWanted(c, "same")
		// (some of them meet a commit)
		c.PS(fmt.Sprintf(`Write-VolumeCache %s -ErrorAction SilentlyContinue`, v.Letter), time.Minute)
		time.Sleep(time.Second)
		c.Expect(c.G.Alive(writer), "B12: fsx stopped (medium check %d): %s", i, fs.FsxVerdict(c.Text(out)))
	}
	c.G.Kill(writer)
	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\kept.txt', 'kept'); Write-VolumeCache %[1]s`, v.Letter), time.Minute)
	c.PS(fmt.Sprintf(`fsutil volume dismount %s: 2>&1 | Out-String`, v.Letter), time.Minute)
	v.Unplug()
	v.HostCheck()
	img := v.PlainImage()
	c.Expect(c.HostReadFS(img)["kept.txt"] != "", "B12: kept.txt is missing on the card that was only looked at again")
	c.DoneWith(img)
	v.Done()
}
