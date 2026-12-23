// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:     "B13",
		Name:   "btrfs-failed-commit",
		OnlyFS: "btrfs",
		Run:    failedCommit,
		Title: "the disk refuses to write in the middle of a commit: the volume turns read-only, all that was there before " +
			"can still be listed and read without a new mount, and it's consistent and whole on the disk",
	})
}

// failedCommit has a commit fail three times, on one volume: with files changed only, with a subvolume deleted
// since the last commit (whose blocks are free from then on), and with snapshots and a subvolume just made.
func failedCommit(c *harness.Ctx) {
	files := image.Files{}
	for i := 0; i < 400; i++ {
		files[fmt.Sprintf("dir%02d/f%03d.bin", i%20, i)] = pattern.Bytes(c.Seed, uint64(7600+i), 100+i*97)
	}
	files["big.bin"] = pattern.Bytes(c.Seed, 7599, 5*mib)
	want := files.Tree()
	v := c.NewVolume(harness.VolumeSpec{ID: "b13", Size: 700 * mib, HostFiles: files, Cached: true})

	for i, change := range []struct{ name, before, script string }{
		{"files", "", ""},
		{"a deleted subvolume",
			fmt.Sprintf(`& %[1]s subvol %[2]s:\ gone; Copy-Item -Recurse %[2]s:\dir0* %[2]s:\gone`, c.Tool("btrtest.exe"), v.Letter),
			fmt.Sprintf(`cmd /c rmdir /s /q %s:\gone`, v.Letter)},
		{"new subvolumes", "",
			fmt.Sprintf(`& %[1]s subvol %[2]s:\ sub; [IO.File]::WriteAllText('%[2]s:\sub\x.txt', 'x'); & %[1]s snapshot %[2]s:\sub %[2]s:\ snap`,
				c.Tool("btrtest.exe"), v.Letter)},
	} {
		if change.before != "" {
			c.MustPS(change.before, 5*time.Minute)
		}
		c.MustPS("Write-VolumeCache "+v.Letter, time.Minute)

		// what isn't committed yet: files made, changed, renamed and deleted all over the volume
		c.PS(fmt.Sprintf(`
$ErrorActionPreference = 'Continue'
foreach ($i in 0..19) {
    $d = '%[1]s:\dir{0:d2}' -f $i
    foreach ($k in 0..29) { [IO.File]::WriteAllText("$d\new$k.txt", 'new' * $k) }
}
mkdir %[1]s:\newdir\deeper | Out-Null
[IO.File]::WriteAllText('%[1]s:\newdir\deeper\a.txt', 'a')`, v.Letter), 5*time.Minute)
		v.Cache.RefuseWrites(true)
		out := c.PS(fmt.Sprintf(`%[1]s
foreach ($k in 0..9) { try { [IO.File]::WriteAllText("%[2]s:\late$k.txt", 'late') } catch { "late$k.txt: $_" } }
try { Write-VolumeCache %[2]s -ErrorAction Stop; 'FLUSHED' } catch { "flush: $_" }
try { [IO.File]::WriteAllText('%[2]s:\after.txt', 'after'); 'WRITTEN' } catch { "after: $_" }`, change.script, v.Letter), 10*time.Minute).Stdout
		refused := v.Cache.Stats().Refused
		c.Logf("B13, %s: %d writes refused; %s", change.name, refused, report.Tail(out, 700))
		c.Expect(refused > 0, "B13, %s: nothing was written while the disk refused writes", change.name)
		c.Expect(!strings.Contains(out, "WRITTEN"), "B13, %s: the volume can still be written to after a failed commit:\n%s", change.name, report.Tail(out, 1500))

		// Everything that the last commit has can be read, and every folder be listed.
		list := c.PS(fmt.Sprintf(`
$e = @()
$n = (Get-ChildItem %[1]s:\ -Recurse -Force -ErrorAction SilentlyContinue -ErrorVariable e | Measure-Object).Count
"LISTED $n"
$e | Where-Object { "$($_.TargetObject)" -notmatch '\\(new|late|sub|snap|gone)' } | ForEach-Object { "LISTERR $($_.TargetObject): $_" }`, v.Letter), 10*time.Minute).Stdout
		c.Expect(!strings.Contains(list, "LISTERR"), "B13, %s: folders can't be listed after a failed commit:\n%s", change.name, report.Head(list, 2000))
		c.Logf("B13, %s: %s", change.name, strings.TrimSpace(report.Head(list, 200)))
		var bad []string
		for n, h := range read(c, v, want) {
			if h != want[n] {
				bad = append(bad, n+": "+h)
			}
		}
		c.Expect(len(bad) == 0, "B13, %s: %d of %d files can't be read after a failed commit: %s",
			change.name, len(bad), len(want), report.Head(strings.Join(bad, "; "), 1000))

		v.Cache.RefuseWrites(false)
		v.Remount()
		for n, h := range read(c, v, want) {
			c.Expect(h == want[n], "B13, %s: %s reads as %s after the next mount", change.name, n, h)
		}
		c.MustPS(fmt.Sprintf(`[IO.File]::WriteAllText('%[1]s:\round%[2]d.txt', 'works again'); Write-VolumeCache %[1]s`, v.Letter, i), time.Minute)
	}
	v.Unmount()
	v.Unplug()
	v.Cache.Stop()
	v.HostCheck()
	v.Done()
}
