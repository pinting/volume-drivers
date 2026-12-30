// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F16",
		Name:  "diskio",
		Run:   testDiskIO,
		Title: "HLK DiskIO through loopback SMB share: alternating-pattern, random, and sequential write-and-verify at 64 KiB QD8 and 4 KiB QD32; zero corruption",
	})
}

const (
	hlkGuest        = `C:\hlkstorage`
	diskioScenarios = "apv;xv;sv;bfs"
	diskioSeconds   = 120
)

var (
	diskioFailRE  = regexp.MustCompile(`(?mi)^.*(?:Result: Fail|Data corruption|mismatch|Unhandled Exception).*$`)
	diskioMovedRE = regexp.MustCompile(`(\d+) bytes transfered`)
	diskioBwRE    = regexp.MustCompile(`Bandwidth: ([\d.]+) MB/s`)
)

func testDiskIO(c *harness.Ctx) {
	bin := c.FetchSuite("fetch-hlk-storage.sh", "hlk-storage/bin/WTTlogcm.dll")

	c.Must(c.Guest.PushTree(filepath.Dir(bin), hlkGuest), "pushing HLK DiskIO")

	v := c.NewVolume(harness.VolumeSpec{
		ID:     "f16",
		Size:   1536 * MiB,
		NVMe:   true,
		Format: luks.LUKS2("aes-xts-plain64", 512, 512),
		Label:  "DISKIO",
	})

	setupShare := harness.RenderPS(`
$ErrorActionPreference = 'Stop'
Remove-SmbShare -Name wldiskio -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force '{{dir}}' | Out-Null
New-SmbShare -Name wldiskio -Path '{{dir}}' -FullAccess Everyone | Out-Null
`, map[string]string{"dir": v.Path("dio")})

	c.MustRunPS(setupShare, 5*time.Minute)

	var problems []string

	for pass, args := range []string{"/b 64KB /q 8", "/b 4KB /q 32"} {
		if problem := runDiskIO(c, v, pass, args); problem != "" {
			problems = append(problems, problem)
		}
	}

	c.RunPS(fmt.Sprintf("Remove-SmbShare -Name wldiskio -Force; Get-ChildItem %s -ErrorAction SilentlyContinue | Remove-Item -Force",
		v.Path("dio")), 5*time.Minute)

	v.Finish()
	c.Expect(len(problems) == 0, "DiskIO found problems:\n%s", strings.Join(problems, "\n"))
}

// runDiskIO runs DiskIO with these arguments, and returns what went wrong or "".
func runDiskIO(c *harness.Ctx, v *harness.Volume, pass int, args string) string {
	log := fmt.Sprintf(`%s\diskio_%d.txt`, hlkGuest, pass)

	if v.FS.Name() == "btrfs" {
		// By default the file used by DiskIO takes up almost all of the free space. On Btrfs rewriting a
		// file like this runs out of space, as it would on Linux. A block that's rewritten goes to a new
		// location (copy-on-write), and the old extent only gets freed once none of it is in use. This
		// resulted in "not enough space on the disk", followed by "data corruption" where these writes
		// had failed. We've seen a file of 512 MB use up all of the available 1366 MB.
		args += fmt.Sprintf(" /s %dMB", v.Spec.Size/MiB/6)
	}

	_, err := c.Guest.RunInteractive(fmt.Sprintf(`cd /d %s && DiskIO.exe /d \\localhost\wldiskio\ %s /t %d /c %s > %s 2>&1`,
		hlkGuest, args, diskioSeconds, diskioScenarios, log), false, time.Minute)

	c.Must(err, "starting DiskIO")

	how := waitDiskIO(c, log)

	c.RunPS("Stop-Process -Name DiskIO -Force -ErrorAction SilentlyContinue", time.Minute)

	if v.FS.Name() == "btrfs" && strings.Contains(c.ReadText(log), "not enough space") {
		c.Logf("what uses the space: %s", c.RunPS(harness.RenderPS(`[IO.DriveInfo]::new('{{l}}').AvailableFreeSpace
& '{{tool}}' devices {{l}}
Write-VolumeCache {{l}}
[IO.DriveInfo]::new('{{l}}').AvailableFreeSpace
& '{{tool}}' devices {{l}}`, map[string]string{"l": v.Letter, "tool": c.Tool("btrtest.exe")}), 2*time.Minute).Stdout)
	}

	deleteTestFiles(c, v.Path("dio"))

	return judgeDiskIO(c, fmt.Sprintf("DiskIO (%s, %s)", args, v.Enc.Name()), how, c.ReadText(log))
}

// waitDiskIO waits until DiskIO has finished, and returns the result.
func waitDiskIO(c *harness.Ctx, log string) string {
	how := "didn't end in time"

	wait.Until(3*diskioSeconds*time.Second+15*time.Minute, 5*time.Second, func() bool {
		out := c.ReadText(log)

		switch {
		case strings.Contains(out, "Start Test: Butterfly"):
			how = "stopped at butterfly seeks"
		case strings.Contains(out, "Results:"):
			how = "ended"
		case strings.Contains(out, "Unhandled Exception"):
			how = "crashed"
		default:
			return false
		}

		return true
	})

	return how
}

// deleteTestFiles deletes the file left behind when DiskIO is stopped during butterfly seeks, so
// that the space is available for the next pass.
func deleteTestFiles(c *harness.Ctx, folder string) {
	c.RunPS(harness.RenderPS(`for ($i = 0; $i -lt 30; $i++) {
    Get-ChildItem '{{dir}}' -Filter 'testfile_*' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
    if (!(Get-ChildItem '{{dir}}' -Filter 'testfile_*' -ErrorAction SilentlyContinue)) { break }
    Start-Sleep 1
}`, map[string]string{"dir": folder}), 2*time.Minute)
}

func judgeDiskIO(c *harness.Ctx, what, how, out string) string {
	passed := strings.Count(out, "Result: Pass")
	failed := diskioFailRE.FindAllString(out, -1)

	var moved int64

	for _, found := range diskioMovedRE.FindAllStringSubmatch(out, -1) {
		bytes, _ := strconv.ParseInt(found[1], 10, 64)
		moved += bytes
	}

	var bandwidths []string

	for _, found := range diskioBwRE.FindAllStringSubmatch(out, -1) {
		bandwidths = append(bandwidths, found[1])
	}

	c.Logf("%s: %s, %d passed, %d failure line(s), %d MiB moved; bandwidths (MB/s): %s",
		what, how, passed, len(failed), moved/MiB, strings.Join(bandwidths, ", "))

	// DiskIO's writes go through the share and are write-through. Btrfs does a commit before returning
	// from each of them, so the total is lower. Before c4c1cf6c it just claimed that they were on the
	// disk.
	atLeast := int64(GiB)

	if c.FS.Name() == "btrfs" {
		atLeast = 256 * MiB
	}

	if moved < atLeast {
		failed = append(failed, fmt.Sprintf("moved only %d bytes", moved))
	}

	if len(failed) == 0 && passed >= 5 {
		return ""
	}

	return fmt.Sprintf("%s: %s, %d passed; %s\n%s",
		what, how, passed, strings.Join(failed[:min(10, len(failed))], " | "), report.Tail(out, 2500))
}
