// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:      "E8",
		Name:    "ext4-journal",
		Run:     testJournal,
		Reboots: true,
		Title:   "journal: dirty Linux journal replayed on writable mount; power cut during metadata storm on volatile-cache disk preserves all acknowledged ops and stays e2fsck clean",
	})
}

func testJournal(c *harness.Ctx) {
	checkReplay(c)
	checkStorm(c)
}

// checkReplay checks that a journal left behind by Linux gets replayed.
func checkReplay(c *harness.Ctx) {
	source := prepareSource(c, ext4img.Opts{SmallFiles: 20}, "small-x")
	part := makePartition(c, "e8_dirty", source, 64)

	c.Must(ext4img.MakeJournalDirty(part.image), "dirtying journal")

	d := attachDisk(c, "e8a", "E8 dirty replay", part, harness.DiskOpts{})
	got := d.mustRunPS(`[IO.File]::ReadAllText('{{l}}:\a.txt')`, time.Minute)

	c.Expect(strings.HasPrefix(got, "JJJJJJ"),
		"E8 dirty journal not replayed on rw mount: got %q", report.Head(got, 80))

	d.mustRunPS(`[IO.File]::WriteAllText('{{l}}:\after_replay.txt', 'ok')`, time.Minute)
	d.finish(d.readTree())
}

// checkStorm cuts the power while files are being created, renamed and deleted.
func checkStorm(c *harness.Ctx) {
	acknowledged, output := c.Tool("e8_ack.txt"), c.Tool("e8_out.txt")
	d := newDisk(c, "e8b", "E8 storm", makePartition(c, "e8_storm", "", 256))
	cache := c.CacheDisk(d.id, d.path, 512)

	defer cache.Stop()

	d.attach(harness.DiskOpts{Cache: cache})
	c.Remove(acknowledged)

	command := d.render(fmt.Sprintf(`%s storm {{l}}:\storm %s %d 600`, c.Tool("e4test.exe"), acknowledged, c.Seed+88))
	pid := c.Spawn(command, output)

	time.Sleep(25 * time.Second)
	c.Expect(c.Guest.Alive(pid), "e4test storm exited before power cut:\n%s", report.Tail(c.ReadText(output), 1500))

	result, err := c.VM.PowerCut([]*nbdcache.Server{cache}, c.Seed+88, 0.5)

	c.Must(err, "E8 power cut")
	c.Logf("E8 power cut: %v", result)
	d.find("after power cut")
	checkStormFiles(c, parseStormLog(c.ReadText(acknowledged)), d.readTree())
	d.eject()
	cache.Stop()
	d.finishClean()
}

// parseStormLog returns the names and contents of the files that must exist.
func parseStormLog(text string) map[string]string {
	files := map[string]string{}

	for line := range strings.Lines(text) {
		if fields := strings.Fields(line); len(fields) == 3 && fields[0] == "CREATE" {
			files[fields[1]] = fields[2]
		}
	}

	return files
}

func checkStormFiles(c *harness.Ctx, files map[string]string, tree ext4img.Tree) {
	c.Expect(len(files) > 0, "E8 storm acknowledged 0 operations")
	c.Logf("E8 verifying %d acknowledged metadata-storm files", len(files))

	var wrong []string

	for name, content := range files {
		entry := tree["storm/"+name]

		if entry == nil {
			wrong = append(wrong, name+": missing")
		} else if entry.Content != ext4img.ComputeCRC([]byte(content)) {
			wrong = append(wrong, fmt.Sprintf("%s: %+v", name, *entry))
		}
	}

	slices.Sort(wrong)
	c.Expect(len(wrong) == 0, "E8 lost %d of %d acknowledged storm operations:\n%s",
		len(wrong), len(files), report.Head(strings.Join(wrong, "\n"), 2000))
}
