// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:      "B9",
		Name:    "btrfs-power-cut",
		Run:     testPowerCut,
		Reboots: true,
		Title:   "power cuts with a volatile disk cache under file operations: the file system stays consistent, and what WinBtrfs has committed is there",
	})
}

// testPowerCut cuts the power three times on the same volume. Everything that programs have flushed
// has to be there, as well as anything that hasn't been flushed but is older than WinBtrfs' commit
// interval of 30 s.
func testPowerCut(c *harness.Ctx) {
	tree := c.PushTree()
	v := c.NewVolume(harness.VolumeSpec{ID: "b9", Size: 4 << 30, Cached: true})

	c.CopyTree(v.Letter, "tree")

	for i, mode := range []string{"journal", "through", "journal"} {
		checkPowerCut(c, v, tree, i, mode)
	}

	v.Eject()
	v.Cache.Stop()
	v.LastVerify(tree.AddPrefix("tree"))
}

func checkPowerCut(c *harness.Ctx, v *harness.Volume, tree image.Tree, number int, mode string) {
	dir := fmt.Sprintf("j%d", number)
	seed := c.Seed + uint64(number)

	c.MustRunPS("New-Item -ItemType Directory "+v.Path(dir)+" | Out-Null", time.Minute)
	time.Sleep(40 * time.Second) // longer than the commit interval

	journal := fs.StartJournal(c, v, mode, dir+"f", seed)

	time.Sleep(time.Duration(37+number*6) * time.Second)
	journal.ExpectRunning()

	result, err := c.VM.PowerCut([]*nbdcache.Server{v.Cache}, seed, 0.5)

	c.Must(err, "power cut")
	c.Logf("B9 power cut %d: %v", number+1, result)
	v.Rediscover()
	v.Mount()

	differences := image.CompareTrees(tree, c.HashGuestTree(v.Path("tree")))

	c.Expect(len(differences) == 0, "B9: files older than the commit interval differ after power cut %d: %s",
		number+1, report.Head(strings.Join(differences, "; "), 1500))

	c.Expect(strings.Contains(c.RunPS("Test-Path "+v.Path(dir), time.Minute).Stdout, "True"),
		"B9: a directory older than the commit interval is gone after power cut %d", number+1)

	journal.Check()
	c.MustRunPS(fmt.Sprintf("Remove-Item -Recurse -Force %s, %sf", v.Path(dir), v.Path(dir)), 5*time.Minute)
}
