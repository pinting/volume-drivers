// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:   "E21",
		Name: "ext4-card-swap",
		Run:  testCardSwap,
		Title: "the card in a reader is swapped for another while it's mounted: nothing of the first one's reaches the second, " +
			"the second one's files are the ones that show, and both stay consistent; one that is only looked at again loses nothing",
	})
}

func testCardSwap(c *harness.Ctx) {
	testSameCard(c)

	src := e4source(c, ext4img.Opts{SmallFiles: 20, NoXattr: true}, "swap")

	for _, partitioned := range []bool{false, true} {
		what := "E21 without a partition table"

		if partitioned {
			what = "E21 with partitions"
		}

		var cards [2]string

		for i := range cards {
			p := mkfsExt4(c, fmt.Sprintf("card%d", i), src, 64)

			runDebugfs(c, p.img, fmt.Sprintf("mkdir only%d", i))
			expectClean(c, p.img, what)

			cards[i] = p.img

			if partitioned {
				cards[i] = wrapMBR(c, fmt.Sprintf("e21_%d", i), p, 512)

				os.Remove(p.img)
			}

			defer os.Remove(cards[i])
		}

		disk := c.Attach("e21", cards[0], harness.DiskOpts{Removable: true})
		letter := ext4fs.WaitLetter(c.Guest, disk, time.Minute)

		c.Expect(letter != "", "%s: no drive letter:\n%s", what, ext4fs.ReadLog(c.Guest))
		c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\kept.txt', 'kept'); Write-VolumeCache %[1]s; [IO.File]::WriteAllBytes('%[1]s:\late.bin', (New-Object byte[] 3000000))`, letter), time.Minute)

		// a handle that stays open over the swap, and data nobody flushed
		holder := c.HoldFile(letter + `:\big5m`)

		c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllBytes('%[1]s:\later.bin', (New-Object byte[] 3000000)); mkdir %[1]s:\late | Out-Null`, letter), time.Minute)
		c.Must(c.VM.ChangeMedium("e21", cards[1]), "%s: swapping the card", what)

		var list string

		wait.Until(time.Minute, time.Second, func() bool {
			list = c.RunPS(fmt.Sprintf(`cmd /c dir /b %s:\ 2>&1 | Out-String`, letter), time.Minute).Stdout

			return strings.Contains(list, "only1")
		})

		c.Expect(strings.Contains(list, "only1") && !strings.Contains(list, "only0"), "%s: the second card's files don't show:\n%s", what, list)
		c.Guest.Kill(holder)
		c.RunPS(fmt.Sprintf(`fsutil volume dismount %s: 2>&1 | Out-String`, letter), time.Minute)
		c.Detach("e21")

		for i, card := range cards {
			img := card

			if partitioned {
				img = singlePartition(c, card, "E21")

				defer os.Remove(img)
			}

			e2fsck(c, img, "-p")
			expectClean(c, img, fmt.Sprintf("%s: card %d", what, i))

			tree := hostManifest(c, img, 512)

			c.Expect(tree[fmt.Sprintf("only%d", i)] != nil && tree[fmt.Sprintf("only%d", 1-i)] == nil, "%s: card %d has the other's files", what, i)
			c.Expect((tree["kept.txt"] != nil) == (i == 0), "%s: card %d: kept.txt is on the wrong card", what, i)
		}
	}
}

// testSameCard has the disk want its medium verified under writes, as Windows' disk driver does
// after a request to a USB stick timed out: the volume stays, and loses nothing. Then the card is
// taken out and put back.
func testSameCard(c *harness.Ctx) {
	p := mkfsExt4(c, "e21s", "", 128)

	defer os.Remove(p.img)

	disk := c.Attach("e21", p.img, harness.DiskOpts{Removable: true})
	letter := ext4fs.WaitLetter(c.Guest, disk, time.Minute)

	c.Expect(letter != "", "E21: no drive letter:\n%s", ext4fs.ReadLog(c.Guest))
	fs.LoadVerifydisk(c, disk)

	out := c.Tool("e21_fsx.txt")
	writer := c.Spawn(fmt.Sprintf("%s fsx %s:\\fsx.bin %d 1000000 8388608 %s", c.Tool("fsx.exe"), letter, c.Seed, c.Tool("e21_model.bin")), out)

	time.Sleep(4 * time.Second)

	for i := 0; i < 12; i++ {
		fs.VerifyWanted(c, "same")
		time.Sleep(time.Second)
		c.Expect(c.Guest.Alive(writer), "E21: fsx stopped (medium check %d): %s", i, fs.FsxVerdict(c.ReadText(out)))
	}

	c.Guest.Kill(writer)

	log := ext4fs.ReadLog(c.Guest)
	checks := strings.Count(log, "it's the same one")

	c.Logf("E21: the medium was looked at %d time(s)", checks)
	c.Expect(checks >= 6, "E21: the medium was looked at %d time(s) only:\n%s", checks, log)

	c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\kept.txt', 'kept'); Write-VolumeCache %[1]s`, letter), time.Minute)
	c.Must(c.VM.ChangeMedium("e21", p.img), "E21: taking the card out and putting it back")

	var text string

	wait.Until(20*time.Second, time.Second, func() bool {
		text = strings.TrimSpace(c.ReadText(letter + `:\kept.txt`))

		return text == "kept"
	})

	c.Expect(text == "kept", "E21: the file isn't there on the card that was put back: %q\n%s", text, ext4fs.ReadLog(c.Guest))
	c.MustRunPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\after.txt', 'after'); Write-VolumeCache %[1]s`, letter), time.Minute)
	c.Detach("e21")
	e2fsck(c, p.img, "-p")
	expectClean(c, p.img, "E21: the same card")

	tree := hostManifest(c, p.img, 512)

	c.Expect(tree["kept.txt"] != nil && tree["after.txt"] != nil, "E21: files are missing on the card that was put back")
}
