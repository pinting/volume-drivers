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
	register(harness.Test{
		ID:   "B13",
		Name: "btrfs-failed-commit",
		Run:  testFailedCommit,
		Title: "the disk refuses to write in the middle of a commit: the volume turns read-only, all that was there before " +
			"can still be listed and read without a new mount, and it's consistent and whole on the disk",
	})
}

// failingChange is what is done before a commit that fails. In the scripts {{tool}} is btrtest.exe.
type failingChange struct {
	name   string
	before string // this is still committed
	script string
}

var failingChanges = []failingChange{
	{name: "files"},
	{
		// (whose blocks are free from then on)
		name:   "a deleted subvolume",
		before: `& {{tool}} subvol {{l}}:\ gone; Copy-Item -Recurse {{l}}:\dir0* {{l}}:\gone`,
		script: `cmd /c rmdir /s /q {{l}}:\gone`,
	},
	{
		name: "new subvolumes",
		script: `& {{tool}} subvol {{l}}:\ sub
[IO.File]::WriteAllText('{{l}}:\sub\x.txt', 'x')
& {{tool}} snapshot {{l}}:\sub {{l}}:\ snap`,
	},
}

// failedCommits is one volume on which commits fail, and what was on it before.
type failedCommits struct {
	c    *harness.Ctx
	v    *harness.Volume
	want image.Tree
}

func testFailedCommit(c *harness.Ctx) {
	files := image.Files{"big.bin": pattern.Bytes(c.Seed, 7599, 5*mib)}

	for i := range 400 {
		files[fmt.Sprintf("dir%02d/f%03d.bin", i%20, i)] = pattern.Bytes(c.Seed, uint64(7600+i), 100+i*97)
	}

	f := &failedCommits{
		c: c,
		v: c.NewVolume(harness.VolumeSpec{
			ID:        "b13",
			Size:      700 * mib,
			HostFiles: files,
			Cached:    true,
		}),
		want: files.Hash(),
	}

	for _, change := range failingChanges {
		f.check(change)
	}

	f.v.Eject()
	f.v.Cache.Stop()
	f.v.LastCheck()
}

func (f *failedCommits) check(change failingChange) {
	if change.before != "" {
		f.c.MustRunPS(f.render(change.before), 5*time.Minute)
	}

	f.c.MustRunPS("Write-VolumeCache "+f.v.Letter, time.Minute)
	f.failCommit(change)
	f.checkFolders(change.name)
	checkFiles(f.c, f.v.Letter, f.want, change.name+", after a failed commit")
	f.v.Cache.RefuseWrites(false)
	f.v.Remount()
	checkFiles(f.c, f.v.Letter, f.want, change.name+", after the next mount")
	f.c.MustRunPS(f.render(`[IO.File]::WriteAllText('{{l}}:\after a round.txt', 'works again')
Write-VolumeCache {{l}} -ErrorAction Stop`), time.Minute)
}

func (f *failedCommits) render(script string) string {
	return renderPS(script, f.v.Letter, "tool", f.c.Tool("btrtest.exe"))
}

// changeFilesScript does what isn't committed yet: files made all over the volume.
const changeFilesScript = `
$ErrorActionPreference = 'Continue'
foreach ($i in 0..19) {
    $d = '{{l}}:\dir{0:d2}' -f $i
    foreach ($k in 0..29) { [IO.File]::WriteAllText("$d\new$k.txt", 'new' * $k) }
}
mkdir {{l}}:\newdir\deeper | Out-Null
[IO.File]::WriteAllText('{{l}}:\newdir\deeper\a.txt', 'a')`

const commitScript = `
foreach ($k in 0..9) { try { [IO.File]::WriteAllText("{{l}}:\late$k.txt", 'late') } catch { "late$k.txt: $_" } }
try { Write-VolumeCache {{l}} -ErrorAction Stop; 'FLUSHED' } catch { "flush: $_" }
try { [IO.File]::WriteAllText('{{l}}:\after.txt', 'after'); 'WRITTEN' } catch { "after: $_" }`

// failCommit has the disk refuse all writes of the next commit.
func (f *failedCommits) failCommit(change failingChange) {
	f.c.RunPS(f.render(changeFilesScript), 5*time.Minute)
	f.v.Cache.RefuseWrites(true)

	out := f.c.RunPS(f.render(change.script+"\n"+commitScript), 10*time.Minute).Stdout
	refused := f.v.Cache.Stats().Refused

	f.c.Logf("B13, %s: %d writes refused; %s", change.name, refused, report.Tail(out, 700))
	f.c.Expect(refused > 0, "B13, %s: nothing was written while the disk refused writes", change.name)
	f.c.Expect(!strings.Contains(out, "WRITTEN"),
		"B13, %s: the volume can still be written to after a failed commit:\n%s", change.name, report.Tail(out, 1500))
}

const listFoldersScript = `
$e = @()
$n = (Get-ChildItem {{l}}:\ -Recurse -Force -ErrorAction SilentlyContinue -ErrorVariable e | Measure-Object).Count
"LISTED $n"
$e | Where-Object { "$($_.TargetObject)" -notmatch '\\(new|late|sub|snap|gone)' } |
    ForEach-Object { "LISTERR $($_.TargetObject): $_" }`

// checkFolders: every folder that the last commit has can be listed.
func (f *failedCommits) checkFolders(what string) {
	list := f.c.RunPS(f.render(listFoldersScript), 10*time.Minute).Stdout

	f.c.Expect(!strings.Contains(list, "LISTERR"),
		"B13, %s: folders can't be listed after a failed commit:\n%s", what, report.Head(list, 2000))

	f.c.Logf("B13, %s: %s", what, strings.TrimSpace(report.Head(list, 200)))
}
