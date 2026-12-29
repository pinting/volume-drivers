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
	checkSameCard(c)
	checkOtherCard(c, "E21 without a partition table", false)
	checkOtherCard(c, "E21 with partitions", true)
}

// checkOtherCard replaces card 0, which has a directory only0, with card 1, which has only1.
func checkOtherCard(c *harness.Ctx, what string, partitioned bool) {
	var cards [2]string

	for i := range cards {
		cards[i] = makeCard(c, i, partitioned)
	}

	letter := attachCard(c, cards[0])
	run := func(script string) {
		c.MustRunPS(harness.RenderPS(script, map[string]string{"l": letter}), time.Minute)
	}

	run(`[IO.File]::WriteAllText('{{l}}:\kept.txt', 'kept')
{{flush}}
[IO.File]::WriteAllBytes('{{l}}:\late.bin', (New-Object byte[] 3000000))`)

	// keep a handle open during the swap, and write data without flushing it
	holder := c.HoldFile(letter + `:\big5m`)

	run(`[IO.File]::WriteAllBytes('{{l}}:\later.bin', (New-Object byte[] 3000000)); mkdir {{l}}:\late | Out-Null`)
	c.Must(c.VM.ChangeMedium("e21", cards[1]), "%s: swapping the card", what)

	var list string

	wait.Until(time.Minute, time.Second, func() bool {
		list = c.RunPS(fmt.Sprintf(`cmd /c dir /b %s:\ 2>&1 | Out-String`, letter), time.Minute).Stdout

		return strings.Contains(list, "only1")
	})

	c.Expect(strings.Contains(list, "only1") && !strings.Contains(list, "only0"),
		"%s: the second card's files don't show:\n%s", what, list)

	c.Guest.Kill(holder)
	c.RunPS(fmt.Sprintf(`fsutil volume dismount %s: 2>&1 | Out-String`, letter), time.Minute)
	c.Detach("e21")

	for i, card := range cards {
		checkCard(c, fmt.Sprintf("%s: card %d", what, i), card, i, partitioned)
	}
}

func makeCard(c *harness.Ctx, number int, partitioned bool) string {
	source := prepareSource(c, ext4img.Opts{SmallFiles: 20, NoXattr: true}, "swap")
	part := makePartition(c, fmt.Sprintf("card%d", number), source, 64)

	changeWithDebugfs(c, part.image, fmt.Sprintf("mkdir only%d", number))
	checkClean(c, part.image, "E21: a new card")

	if !partitioned {
		return part.image
	}

	disk := wrapMBR(c, fmt.Sprintf("e21_%d", number), part, 512)

	os.Remove(part.image)

	return disk
}

// attachCard inserts a card into the reader and returns its drive letter.
func attachCard(c *harness.Ctx, card string) string {
	disk := c.Attach("e21", card, harness.DiskOpts{Removable: true})
	letter := ext4fs.WaitLetter(c.Guest, disk, time.Minute)

	c.Expect(letter != "", "E21: no drive letter:\n%s", ext4fs.ReadLog(c.Guest))

	return letter
}

// checkCard checks that a card is consistent and only has its own files.
func checkCard(c *harness.Ctx, what, card string, number int, partitioned bool) {
	img := card

	if partitioned {
		img = extractPartition(c, card, what)
	}

	repair(c, img, "-p")
	checkClean(c, img, what)

	tree := readHostTree(c, img, 512)
	own, other := tree[fmt.Sprintf("only%d", number)], tree[fmt.Sprintf("only%d", 1-number)]

	c.Expect(own != nil && other == nil, "%s has the other's files", what)
	c.Expect((tree["kept.txt"] != nil) == (number == 0), "%s: kept.txt is on the wrong card", what)
	os.Remove(img)
	os.Remove(card)
}

// checkSameCard makes the disk report that its medium has to be verified while files are being
// written. Windows' disk driver does this if a request to a USB stick has timed out. The volume has
// to stay mounted and mustn't lose anything. After this the card is taken out and inserted again.
func checkSameCard(c *harness.Ctx) {
	card := makePartition(c, "e21s", "", 128).image
	letter := attachCard(c, card)
	vars := map[string]string{"l": letter}

	fs.LoadVerifyFilter(c, c.DiskNumber("e21"))
	checkVerifiedCard(c, letter)

	script := harness.RenderPS(`[IO.File]::WriteAllText('{{l}}:\kept.txt', 'kept'); {{flush}}`, vars)

	c.MustRunPS(script, time.Minute)
	c.Must(c.VM.ChangeMedium("e21", card), "E21: taking the card out and putting it back")

	var text string

	wait.Until(20*time.Second, time.Second, func() bool {
		text = strings.TrimSpace(c.ReadText(letter + `:\kept.txt`))

		return text == "kept"
	})

	c.Expect(text == "kept",
		"E21: the file isn't there on the card that was put back: %q\n%s", text, ext4fs.ReadLog(c.Guest))

	script = harness.RenderPS(`[IO.File]::WriteAllText('{{l}}:\after.txt', 'after'); {{flush}}`, vars)

	c.MustRunPS(script, time.Minute)
	c.Detach("e21")
	repair(c, card, "-p")
	checkClean(c, card, "E21: the same card")

	tree := readHostTree(c, card, 512)

	c.Expect(tree["kept.txt"] != nil && tree["after.txt"] != nil,
		"E21: files are missing on the card that was put back")

	os.Remove(card)
}

func checkVerifiedCard(c *harness.Ctx, letter string) {
	output := c.Tool("e21_fsx.txt")
	command := fmt.Sprintf(`%s fsx %s:\fsx.bin %d 1000000 8388608 %s`, c.Tool("fsx.exe"), letter, c.Seed, c.Tool("e21_model.bin"))
	writer := c.Spawn(command,
		output)

	time.Sleep(4 * time.Second)

	for i := range 12 {
		fs.RequestVerify(c, "same")
		time.Sleep(time.Second)
		c.Expect(c.Guest.Alive(writer), "E21: fsx stopped (medium check %d): %s", i, fs.FindVerdict(c.ReadText(output)))
	}

	c.Guest.Kill(writer)

	log := ext4fs.ReadLog(c.Guest)
	checks := strings.Count(log, "it's the same one")

	c.Logf("E21: the medium was looked at %d time(s)", checks)
	c.Expect(checks >= 6, "E21: the medium was looked at %d time(s) only:\n%s", checks, log)
}
