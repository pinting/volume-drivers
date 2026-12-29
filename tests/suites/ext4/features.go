// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	_ "embed"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E2",
		Name:  "ext4-features",
		Run:   testFeatures,
		Title: "feature matrix: all 30 mkfs profiles read from Windows identically to host core, then written from Windows and verified with e2fsck + host manifest",
	})
}

// featureWriteScript gets run on each writable volume. It creates files and directories, appends, renames (including to
// another directory and only changing the case), creates hard links and symlinks, truncates and extends, creates and
// deletes 300 files in an htree directory, deletes recursively, and modifies files created by Linux.
//
//go:embed feature_writes.ps1
var featureWriteScript string

// profileDisk is a disk with filesystems for several profiles.
type profileDisk struct {
	id    string
	path  string
	opts  harness.DiskOpts
	names []string       // names of the profiles, by partition
	want  []ext4img.Tree // contents as read by the host
}

func testFeatures(c *harness.Ctx) {
	const perDisk = 6

	var ordinary, large []ext4img.Profile // depending on the sector size

	for _, profile := range ext4img.ListProfiles() {
		if profile.Sector > 512 {
			large = append(large, profile)
		} else {
			ordinary = append(ordinary, profile)
		}
	}

	number := 0

	for profiles := range slices.Chunk(ordinary, perDisk) {
		checkProfiles(c, buildProfileDisk(c, number, profiles))

		number++
	}

	for _, profile := range large {
		checkProfiles(c, buildProfileDisk(c, number, []ext4img.Profile{profile}))

		number++
	}
}

func buildProfileDisk(c *harness.Ctx, number int, profiles []ext4img.Profile) *profileDisk {
	d := &profileDisk{id: fmt.Sprintf("e2%c", 'a'+number)}

	var parts []partition

	for _, profile := range profiles {
		part := buildProfile(c, profile)

		if profile.Name == "journal-replay" {
			c.Must(ext4img.MakeJournalDirty(part.image), "dirtying journal-replay image")
		}

		tree := readHostTree(c, part.image, profile.Sector)

		if profile.Name == "journal-replay" {
			c.Expect(tree["a.txt"].Content == ext4img.ComputeCRC([]byte("JJJJJJ")),
				"host core did not replay journal-replay image")
		}

		d.names = append(d.names, profile.Name)
		d.want = append(d.want, tree)
		parts = append(parts, part)
	}

	if sector := profiles[0].Sector; sector > 512 {
		d.opts.Sector = sector
		d.path = wrapMBR(c, d.id, parts[0], sector)
	} else {
		d.path = wrapGPT(c, d.id, parts)
	}

	for _, part := range parts {
		os.Remove(part.image)
	}

	return d
}

func checkProfiles(c *harness.Ctx, d *profileDisk) {
	d.checkReading(c)
	d.checkWriting(c)
	c.DoneWith(d.path)
}

// checkReading checks that on a read-only disk all volumes have the same contents as on the host,
// and that nothing is written.
func (d *profileDisk) checkReading(c *harness.Ctx) {
	hash := hashImage(c, d.path)
	opts := d.opts
	opts.ReadOnly = true
	volumes := waitVolumes(c, c.Attach(d.id, d.path, opts), len(d.names), "read-only "+d.id)

	for i, name := range d.names {
		checkTree(c, name, d.want[i], readGuestTree(c, volumes[i+1].Letter()))
	}

	c.Detach(d.id)
	checkUnchanged(c, d.path, hash, "read-only "+d.id)
}

// checkWriting makes changes to all volumes in Windows. The host has to find them clean, and see
// the same contents as Windows.
func (d *profileDisk) checkWriting(c *harness.Ctx) {
	volumes := waitVolumes(c, c.Attach(d.id, d.path, d.opts), len(d.names), "writable "+d.id)

	var shown []ext4img.Tree

	for i, name := range d.names {
		letter := volumes[i+1].Letter()
		script := harness.RenderPS(featureWriteScript, map[string]string{"letter": letter})
		out := c.RunPS(script, 30*time.Minute).Stdout

		c.Expect(strings.Contains(out, "ERRORS=0"), "%s: Windows write pass failed:\n%s", name, report.Tail(out, 3000))

		shown = append(shown, readGuestTree(c, letter))
	}

	ejectDisk(c, d.id)

	images := extractPartitions(c, d.path)

	c.Expect(len(images) == len(d.names), "%s: extracted %d filesystems, want %d", d.id, len(images), len(d.names))

	for i, img := range images {
		what := d.names[i] + " (after Windows writes)"

		checkClean(c, img, what)
		checkTree(c, what, readHostTree(c, img, d.opts.Sector), shown[i])
		os.Remove(img)
	}
}
