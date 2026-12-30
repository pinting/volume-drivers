// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/nbdcache"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
)

func init() {
	register(harness.Test{
		ID:      "B45",
		Name:    "btrfs-failed-balance",
		OnlyEnc: "none",
		Run:     testFailedBalance,
		Title: "a balance comes to a sector that can't be read and stops: nothing is lost, neither the files that weren't on the " +
			"disk yet, and the volume can be used further without a new mount and is consistent on the disk",
	})
}

const (
	balanceFiles = 300 // number of files at first, most of which are moved before the bad sector is found
	balanceLate  = 200 // number of files written right before the balance
)

const makeBalanceFilesScript = `
$ErrorActionPreference = 'Stop'
$r = New-Object Random {{seed}}
New-Item -ItemType Directory -Force {{l}}:\{{dir}} | Out-Null
for ($i = 0; $i -lt {{count}}; $i++) {
    $b = New-Object byte[] (4096 + $r.Next(60000))
    $r.NextBytes($b)
    [IO.File]::WriteAllBytes(('{{l}}:\{{dir}}\f{0:d3}.bin' -f $i), $b)
}`

const hashBalanceFilesScript = `
$sha = [Security.Cryptography.SHA256]::Create()
Get-ChildItem {{l}}:\ -Recurse -File | Sort-Object FullName | ForEach-Object {
    $h = try { [BitConverter]::ToString($sha.ComputeHash([IO.File]::ReadAllBytes($_.FullName))) } catch { 'ERROR' }
    "$($_.FullName.Substring(3)) $h"
}`

func testFailedBalance(c *harness.Ctx) {
	a := newArray(c, "b45", "single", 1)

	a.makeBalanceFiles("first", balanceFiles, 1)
	a.remount()

	extents := a.listDataOnDisk()

	c.Expect(len(extents) >= balanceFiles, "B45: only %d extents are on the disk", len(extents))

	// The first is in the first step of the balance, the others when it has already moved some.
	for i, k := range []int{len(extents) / 20, len(extents) / 2, len(extents) - 2} {
		a.checkBalanceFailing(i, extents[k])
	}

	want := a.hashBalanceFiles()

	runTool(c, "balance", a.letter)
	a.remount()
	c.Expect(a.hashBalanceFiles() == want, "B45: files have changed after the last balance")
	a.finish()
}

func (a *array) makeBalanceFiles(dir string, count, seed int) {
	script := renderPS(makeBalanceFilesScript, a.letter, "dir", dir, "count", count, "seed", a.c.Seed&0xffffff+uint64(seed))

	a.c.MustRunPS(script, 10*time.Minute)
}

func (a *array) hashBalanceFiles() string {
	out := strings.TrimSpace(a.c.MustRunPS(renderPS(hashBalanceFilesScript, a.letter), 10*time.Minute))

	a.c.Expect(!strings.Contains(out, "ERROR"), "B45: a file can't be read")

	return out
}

// listDataOnDisk returns where the files' extents are on the disk, in the order of their addresses.
func (a *array) listDataOnDisk() []int64 {
	fs := a.copyMedium(0)

	defer os.Remove(fs)

	chunks := readChunks(a.c, fs)
	lines, err := btrfsfs.DumpTree("2", fs)

	a.c.Must(err, "reading the extent tree")

	var (
		found   []int64
		address int64
	)

	for _, line := range lines {
		var item, size int64

		line = strings.TrimSpace(line)

		if n, _ := fmt.Sscanf(line, "item %d key (%d EXTENT_ITEM %d)", &item, &address, &size); n == 3 {
			continue
		}

		if strings.Contains(line, "flags DATA") {
			found = append(found, findOnDisk(a.c, chunks, address))
		}
	}

	return found
}

// checkBalanceFailing writes some files, and then runs a balance that can't read a sector. The volume
// stays mounted, and more files are written to it afterwards.
func (a *array) checkBalanceFailing(round int, sector int64) {
	what := fmt.Sprintf("B45, round %d", round+1)

	a.disks[0].FailReads(nbdcache.Range{Start: sector, End: sector + 4096})
	a.makeBalanceFiles(fmt.Sprintf("late%d", round), balanceLate, 10+round)

	before := a.countFailedReads()
	out, ok := tryTool(a.c, "balance", a.letter)

	a.c.Logf("%s: the sector at %d: %s", what, sector, strings.TrimSpace(out))
	a.c.Expect(!ok, "%s: the balance says that all went well", what)
	a.c.Expect(a.countFailedReads() > before, "%s: no read failed", what)
	a.repairDisks()

	want := a.hashBalanceFiles()
	count := strings.Count(want, "\n") + 1
	files := balanceFiles + (round+1)*balanceLate + round*balanceLate/4

	a.c.Expect(count == files, "%s: there are %d files, not %d", what, count, files)
	a.makeBalanceFiles(fmt.Sprintf("after%d", round), balanceLate/4, 20+round)

	want = a.hashBalanceFiles()

	a.remount()
	a.c.Expect(a.hashBalanceFiles() == want, "%s: files have changed after the next mount", what)

	fs := a.copyMedium(0)

	defer os.Remove(fs)

	a.c.HostCheckFS(fs, what)
}
