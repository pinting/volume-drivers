// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:    "E2",
		Name:  "ext4-features",
		Run:   testFeatureMatrix,
		Title: "feature matrix: all 30 mkfs profiles read from Windows identically to host core, then written from Windows and verified with e2fsck + host manifest",
	})
}

// featureWriteScript exercises file/dir creation, append, case-only and cross-dir rename,
// hard links, symlinks, truncate/extend, 300-entry htree churn, recursive delete, and
// modifying Linux-created entries on every writable feature-matrix volume.
const featureWriteScript = `
$ErrorActionPreference = 'Continue'
$errs = 0
function TryOp([scriptblock]$fn) {
    try { & $fn } catch { $script:errs++; "ERR " + $_.Exception.Message }
}

$vol = '{{letter}}:\'
$work = $vol + 'win'
TryOp { New-Item -ItemType Directory "$work\d1\d2\d3" -Force -ErrorAction Stop | Out-Null }

$rng = New-Object Random 2026
foreach ($size in 0, 1, 4095, 4096, 65537, 300001) {
    TryOp {
        $buf = New-Object byte[] $size
        $rng.NextBytes($buf)
        [IO.File]::WriteAllBytes("$work\f$size.bin", $buf)
    }
}
TryOp { [IO.File]::AppendAllText("$work\f1.bin", 'appended') }
TryOp { [IO.File]::WriteAllText("$work\a.txt", 'hello') }
TryOp { Rename-Item "$work\a.txt" 'A.TXT' -ErrorAction Stop }
TryOp { Move-Item "$work\A.TXT" "$work\d1\d2\d3\moved.txt" -ErrorAction Stop }
TryOp { cmd /c mklink /H "$work\hard.bin" "$work\f4096.bin" | Out-Null; if ($LASTEXITCODE) { throw 'mklink /H' } }
TryOp { cmd /c mklink "$work\sym.txt" "d1\d2\d3\moved.txt" | Out-Null; if ($LASTEXITCODE) { throw 'mklink' } }
TryOp {
    $f = [IO.File]::Open("$work\f65537.bin", 'Open', 'ReadWrite')
    $f.SetLength(10000)
    $f.SetLength(200000)
    $f.Close()
}
TryOp { 1..300 | ForEach-Object { [IO.File]::WriteAllText("$work\d1\many_$_.txt", "$_") } }
TryOp { 1..300 | Where-Object { $_ % 3 -eq 0 } | ForEach-Object { Remove-Item "$work\d1\many_$_.txt" -ErrorAction Stop } }
TryOp {
    New-Item -ItemType Directory "$work\gone\x\y" -Force -ErrorAction Stop | Out-Null
    1..20 | ForEach-Object { [IO.File]::WriteAllText("$work\gone\x\y\$_", 'z') }
    Remove-Item -Recurse "$work\gone" -ErrorAction Stop
}
# Which file is first depends on the volume's random hash seed: it may be the one whose name ends in dots,
# which only a \\?\ path keeps (Remove-Item fails on it on NTFS too).
TryOp {
    $first = (Get-ChildItem $vol -File -Force | Select-Object -First 1).Name
    [IO.File]::Delete('\\?\' + $vol + $first)
    if ((Get-ChildItem $vol -File -Force).Name -ccontains $first) { throw "still there after deleting it: $first" }
}
TryOp {
    Get-ChildItem $vol -Directory -Force |
        Where-Object { $_.Name -ne 'lost+found' -and $_.Name -ne 'win' -and $_.Name -ne '$RECYCLE.BIN' } |
        Select-Object -First 1 |
        Rename-Item -NewName 'renamed by windows' -ErrorAction Stop
}
"ERRORS=$errs"
`

func testFeatureMatrix(c *harness.Ctx) {
	type specialProfile struct {
		part    ext4Part
		profile ext4img.Profile
	}

	var batches [][]ext4Part
	var batch []ext4Part
	var special []specialProfile
	wants := map[string]ext4img.Tree{}

	for _, prof := range ext4img.Profiles() {
		part := buildProfile(c, prof)
		if prof.Name == "journal-replay" {
			c.Must(ext4img.DirtyJournal(part.img), "dirtying journal-replay image")
		}
		wants[prof.Name] = hostManifest(c, part.img, max(prof.Sector, 512))
		if prof.Name == "journal-replay" {
			c.Expect(wants[prof.Name]["a.txt"].Content == ext4img.CrcOf([]byte("JJJJJJ")),
				"host core did not replay journal-replay image")
		}
		if prof.Sector > 512 {
			special = append(special, specialProfile{part, prof})
			continue
		}
		batch = append(batch, part)
		if len(batch) == 6 {
			batches = append(batches, batch)
			batch = nil
		}
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}

	for i, group := range batches {
		id := fmt.Sprintf("e2%c", 'a'+i)
		disk := wrapGPT(c, id, group, "8300")
		names := make([]string, len(group))
		for j, p := range group {
			names[j] = p.name
			os.Remove(p.img)
		}
		verifyProfileDisk(c, id, disk, harness.DiskOpts{}, names, wants)
		os.Remove(disk)
	}

	for i, sp := range special {
		id := fmt.Sprintf("e2s%d", i)
		disk := c.Path(id + ".disk")
		_, err := image.MBRDisk(disk, []image.Part{{Source: sp.part.img, Size: sp.part.size, MBR: 0x83}},
			diskSizeFor([]ext4Part{sp.part}), sp.profile.Sector)
		c.Must(err, "creating 4Kn disk %s", disk)
		os.Remove(sp.part.img)
		verifyProfileDisk(c, id, disk, harness.DiskOpts{Sector: sp.profile.Sector}, []string{sp.part.name}, wants)
		os.Remove(disk)
	}
}

func verifyProfileDisk(c *harness.Ctx, id, disk string, baseOpts harness.DiskOpts, names []string, wants map[string]ext4img.Tree) {
	// Pass 1: read-only mount — every profile must match host core with zero disk writes.
	roHash := imageHash(c, disk)
	roOpts := baseOpts
	roOpts.ReadOnly = true
	diskNum := c.Attach(id, disk, roOpts)
	vols := waitExt4Volumes(c, diskNum, len(names), "read-only "+id)
	for i, name := range names {
		expectManifest(c, name, wants[name], guestWalk(c, vols[i+1].Letter()+`:\`))
	}
	c.Detach(id)
	expectImageUnchanged(c, disk, roHash, "read-only "+id)

	// Pass 2: writable mount — mutate every volume from Windows, eject cleanly, verify e2fsck + manifest.
	diskNum = c.Attach(id, disk, baseOpts)
	vols = waitExt4Volumes(c, diskNum, len(names), "writable "+id)
	guestTrees := make([]ext4img.Tree, len(names))
	for i, name := range names {
		vol, ok := vols[i+1]
		c.Expect(ok, "%s: not mounted for writing", name)
		letter := vol.Letter()
		out := c.PS(harness.RenderPS(featureWriteScript, map[string]string{"letter": letter}), 30*time.Minute).Stdout
		roCheck := c.PS(fmt.Sprintf(`(fsutil fsinfo volumeinfo %s: | Out-String) -match 'Is ReadOnly'`, letter), time.Minute).Stdout
		if strings.Contains(roCheck, "True") {
			c.Logf("%s: mounted read-only, writes refused as expected", name)
		} else {
			c.Expect(strings.Contains(out, "ERRORS=0"), "%s: Windows write pass failed:\n%s", name, report.Tail(out, 3000))
		}
		guestTrees[i] = guestWalk(c, letter+`:\`)
	}
	ejectAndDetach(c, id)

	imgs := extractExt4Partitions(c, disk)
	c.Expect(len(imgs) == len(names), "%s: extracted %d filesystems, want %d", id, len(imgs), len(names))
	for i, img := range imgs {
		expectClean(c, img, names[i]+" after Windows writes")
		hostTree := hostManifest(c, img, max(baseOpts.Sector, 512))
		expectManifest(c, names[i]+" (after Windows writes)", hostTree, guestTrees[i])
		os.Remove(img)
	}
}
