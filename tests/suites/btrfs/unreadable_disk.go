// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"maps"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "B16",
		Name:    "btrfs-unreadable-disk",
		OnlyEnc: "none",
		Run:     testUnreadableDisk,
		Title: "disks that can't be read any more (I/O errors), one after the other, in a file system with two copies of everything, " +
			"RAID1, RAID10, RAID5 and RAID6: all is read from the others and repaired; what no disk has is an error, never wrong contents",
	})
}

func testUnreadableDisk(c *harness.Ctx) {
	files := image.Files{
		"large.bin": pattern.Bytes(c.Seed, 7801, 3*mib),
		"odd.bin":   pattern.Bytes(c.Seed, 7802, mib+777),
	}

	for i := range 60 {
		files[fmt.Sprintf("dir%d/f%02d.bin", i%4, i)] = pattern.Bytes(c.Seed, uint64(7810+i), 100+i*3001)
	}

	for _, r := range redundant {
		checkUnreadableDisks(c, r, files)
	}
}

func checkUnreadableDisks(c *harness.Ctx, r raid, files image.Files) {
	a := newArray(c, r.getID("b16"), r.profile, r.disks)

	a.createNoCOW("nocow")
	putFiles(c, a.letter, files, "cow", "nocow")

	want := image.MergeTrees(files.Hash().AddPrefix("cow"), files.Hash().AddPrefix("nocow"))

	a.remount()
	a.checkFiles(want, "nothing failing")
	checkEachFailing(a, r, want)
	a.remount()
	a.checkFiles(want, "all disks working again")
	checkClean(c, a.letter, r.profile+", after the repairs")
	a.remount()
	a.checkFiles(want, "after a scrub")
	checkNoneReadable(a, want)
	a.finish()
}

// checkEachFailing makes each disk (or each copy for dup) unreadable, one after another, and adds a
// file to want each time.
func checkEachFailing(a *array, r raid, want image.Tree) {
	faults := listFaults(a, r)

	for i, fail := range faults {
		// Each round also reads what the previous one has repaired. So the disk that had failed then
		// needs to have the correct data now.
		before := a.countFailedReads()
		when := fmt.Sprintf("part %d of %d unreadable", i+1, len(faults))

		a.c.Logf("B16 %s: %s", r.profile, when)
		fail()
		a.remount()
		a.checkFiles(want, when)

		name := fmt.Sprintf("written%d.bin", i)
		written := image.Files{name: pattern.Bytes(a.c.Seed, uint64(7900+i), 300000+i)}

		putFiles(a.c, a.letter, written, "cow")
		maps.Copy(want, written.Hash().AddPrefix("cow"))

		failed := a.countFailedReads() - before

		a.c.Logf("B16 %s, %s: %d reads failed", r.profile, when, failed)
		// The second copy of dup is on the same disk, and only read if the first one is bad.
		a.c.Expect(failed > 0 || r.profile == "dup" && i > 0, "B16 %s, %s: no read failed", r.profile, when)
		a.repairDisks()
	}
}

// listFaults returns functions that make as much of the array fail as it can survive, in all
// possible ways.
func listFaults(a *array, r raid) []func() {
	var faults []func()

	if r.profile == "dup" {
		for _, side := range a.findCopies("") {
			faults = append(faults, func() {
				a.disks[0].FailReads(side...)
			})
		}

		return faults
	}

	for i := range r.disks {
		faults = append(faults, func() {
			a.failDisks(i, r.faulty)
		})
	}

	return faults
}

// checkNoneReadable makes all disks unreadable. There should be errors rather than wrong contents,
// and everything should work again afterwards.
func checkNoneReadable(a *array, want image.Tree) {
	a.failDisks(0, len(a.disks))

	wrong := findDifferences(want, readHashes(a.c, a.letter, want), true)

	a.c.Expect(len(wrong) == 0, "B16 %s: %d files have other contents while no disk can be read: %s",
		a.profile, len(wrong), report.Head(strings.Join(wrong, "; "), 1200))

	a.repairDisks()
	a.remount()
	a.checkFiles(want, "after no disk could be read")
}
