// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/targets/fs/ext4img"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/common/report"
)

func init() {
	register(harness.Test{
		ID:      "E8",
		Name:    "ext4-journal",
		Run:     testJournal,
		Reboots: true,
		Title:   "journal: dirty Linux journal replayed on writable mount; power cut during metadata storm on volatile-cache disk preserves all acknowledged ops and stays e2fsck clean",
	})
	register(harness.Test{
		ID:      "E9",
		Name:    "ext4-orphans",
		Run:     testOrphans,
		Reboots: true,
		Title:   "orphans: Linux orphan lists and orphan files cleaned at mount; Windows delete-on-close and POSIX delete; power cut with open-unlinked file recovers cleanly",
	})
}

// ---- E8: Journal Replay & Power-Cut Recovery ----

func testJournal(c *harness.Ctx) {
	testDirtyLinuxJournalReplay(c)
	testPowerCutDuringMetadataStorm(c)
}

func testDirtyLinuxJournalReplay(c *harness.Ctx) {
	src := e4source(c, ext4img.Opts{SmallFiles: 20}, "small-x")
	part := mkfsExt4(c, "e8_dirty", src, 64)
	c.Must(ext4img.DirtyJournal(part.img), "dirtying journal")

	disk, diskNum, letter := attachSingleExt4(c, "e8a", part, harness.DiskOpts{}, "E8 dirty replay")
	defer os.Remove(disk)

	got := c.MustPS(fmt.Sprintf(`[IO.File]::ReadAllText('%s:\a.txt')`, letter), time.Minute)
	c.Expect(strings.HasPrefix(got, "JJJJJJ"), "E8 dirty journal not replayed on rw mount: got %q", report.Head(got, 80))
	c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%s:\after_replay.txt', 'ok')`, letter), time.Minute)
	dismountAndVerify(c, "e8a", diskNum, letter, disk, "E8 dirty replay rw", guestWalk(c, letter+`:\`), 512)
}

func testPowerCutDuringMetadataStorm(c *harness.Ctx) {
	part := mkfsExt4(c, "e8_storm", "", 256)
	disk := wrapMBR(c, "e8b", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)

	cache := c.CacheDisk("e8b", disk, 512)
	defer cache.Stop()

	diskNum := c.Attach("e8b", disk, harness.DiskOpts{Cache: cache})
	letter := waitExt4Volumes(c, diskNum, 1, "E8 storm")[1].Letter()

	ackFile := c.Tool("e8_ack.txt")
	outFile := c.Tool("e8_out.txt")
	c.PS("Remove-Item "+ackFile+" -ErrorAction SilentlyContinue", time.Minute)

	pid := c.Spawn(fmt.Sprintf(`%s storm %s:\storm %s %d 600`, c.Tool("e4test.exe"), letter, ackFile, c.Seed+88), outFile)
	time.Sleep(25 * time.Second)
	c.Expect(c.G.Alive(pid), "e4test storm exited before power cut:\n%s", report.Tail(c.Text(outFile), 1500))

	res, err := c.VM.PowerCut([]*nbdcache.Server{cache}, c.Seed+88, 0.5, 15*time.Minute)
	c.Must(err, "E8 power cut")
	c.Logf("E8 power cut: %v", res)

	diskNum = c.DiskNumber("e8b")
	letter = waitExt4Volumes(c, diskNum, 1, "E8 after power cut")[1].Letter()

	wantFiles := parseStormAckLog(c.Text(ackFile))
	c.Expect(len(wantFiles) > 0, "E8 storm acknowledged 0 operations")
	c.Logf("E8 verifying %d acknowledged metadata-storm files", len(wantFiles))

	walk := guestWalk(c, letter+`:\`)
	missing := 0
	for rel, body := range wantFiles {
		entry := walk["storm/"+rel]
		if entry == nil || entry.Content != ext4img.CrcOf([]byte(body)) {
			missing++
			if missing <= 10 {
				c.Logf("E8 missing/wrong: storm/%s got=%+v", rel, entry)
			}
		}
	}
	c.Expect(missing == 0, "E8 lost %d of %d acknowledged storm operations", missing, len(wantFiles))
	ejectClean(c, "e8b")
	cache.Stop()
	verifyAllClean(c, disk, "E8 after power cut", true)
}

func parseStormAckLog(text string) map[string]string {
	want := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "CREATE" {
			want[fields[1]] = fields[2]
		}
	}
	return want
}

// ---- E9: Orphan Inode Processing ----

func testOrphans(c *harness.Ctx) {
	for _, tc := range []struct {
		name string
		opts []string
	}{
		{"list", []string{"-O", "^orphan_file"}},
		{"file", []string{"-O", "orphan_file"}},
	} {
		testLinuxAndWindowsOrphans(c, tc.name, tc.opts)
	}
	testPowerCutWithOpenUnlinkedFile(c)
}

func testLinuxAndWindowsOrphans(c *harness.Ctx, variant string, mkfsOpts []string) {
	part := mkfsExt4(c, "e9_"+variant, "", 64, mkfsOpts...)
	// Leave an open-unlinked inode on the orphan list/file via e4walk.
	runHostWalkScript(c, part.img, "e9_"+variant,
		"create orph 644\nwrite orph 0 524288 9\nhold orph\nunlink orph\ncommit\n")

	id := "e9" + variant
	disk, _, letter := attachSingleExt4(c, id, part, harness.DiskOpts{}, "E9 "+variant)
	defer os.Remove(disk)

	out := runE4Test(c, fmt.Sprintf(`orphans %s:\`, letter), 5*time.Minute)
	c.Expect(strings.Contains(out, "ORPHANS_OK"), "E9 %s: %s", variant, out)
	ejectClean(c, id)
	verifyAllClean(c, disk, "E9 "+variant, true)
}

func testPowerCutWithOpenUnlinkedFile(c *harness.Ctx) {
	part := mkfsExt4(c, "e9_cut", "", 128)
	disk := wrapMBR(c, "e9cut", part, 512)
	os.Remove(part.img)
	defer os.Remove(disk)

	cache := c.CacheDisk("e9cut", disk, 512)
	defer cache.Stop()

	diskNum := c.Attach("e9cut", disk, harness.DiskOpts{Cache: cache})
	letter := waitExt4Volumes(c, diskNum, 1, "E9 cut")[1].Letter()

	outFile := c.Tool("e9_hold.txt")
	c.PS("Remove-Item "+outFile+" -ErrorAction SilentlyContinue", time.Minute)
	c.Spawn(fmt.Sprintf(`%s holdunlink %s:\unlinked.bin`, c.Tool("e4test.exe"), letter), outFile)

	ready := false
	for i := 0; i < 30; i++ {
		if strings.Contains(c.Text(outFile), "HOLD_READY") {
			ready = true
			break
		}
		time.Sleep(time.Second)
	}
	c.Expect(ready, "E9 holdunlink did not reach HOLD_READY:\n%s", c.Text(outFile))

	res, err := c.VM.PowerCut([]*nbdcache.Server{cache}, c.Seed+99, 0.5, 15*time.Minute)
	c.Must(err, "E9 power cut")
	c.Logf("E9 power cut: %v", res)

	diskNum = c.DiskNumber("e9cut")
	letter = waitExt4Volumes(c, diskNum, 1, "E9 after power cut")[1].Letter()
	exists := c.PS(fmt.Sprintf(`Test-Path %s:\unlinked.bin`, letter), time.Minute).Stdout
	c.Expect(!strings.Contains(exists, "True"), "E9 unlinked file reappeared after power cut")

	ejectClean(c, "e9cut")
	cache.Stop()
	verifyAllClean(c, disk, "E9 after power cut", true)
}
