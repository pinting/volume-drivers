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
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F16",
		Name:  "diskio",
		Run:   diskio,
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

func diskio(c *harness.Ctx) {
	bin := c.FetchSuite("fetch-hlk-storage.sh", "hlk-storage/bin/WTTlogcm.dll")
	c.Must(c.G.PushTree(filepath.Dir(bin), hlkGuest), "pushing HLK DiskIO")

	v := c.NewVolume(harness.VolumeSpec{
		ID:     "f16",
		Size:   1536 * MiB,
		NVMe:   true,
		Format: luks.LUKS2("aes-xts-plain64", 512, 512),
		Label:  "DISKIO",
	})
	dumps := c.Bugchecks()

	setupShare := harness.RenderPS(`
$ErrorActionPreference = 'Stop'
Remove-SmbShare -Name wldiskio -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force '{{dir}}' | Out-Null
New-SmbShare -Name wldiskio -Path '{{dir}}' -FullAccess Everyone | Out-Null
`, map[string]string{"dir": v.Path("dio")})
	c.MustPS(setupShare, 5*time.Minute)

	var problems []string
	for idx, args := range []string{"/b 64KB /q 8", "/b 4KB /q 32"} {
		if msg := runDiskIOPass(c, v, idx, args); msg != "" {
			problems = append(problems, msg)
		}
	}

	c.ExpectNoNewBugchecks(dumps)
	c.PS(fmt.Sprintf("Remove-SmbShare -Name wldiskio -Force; Get-ChildItem %s -ErrorAction SilentlyContinue | Remove-Item -Force",
		v.Path("dio")), 5*time.Minute)
	c.ExpectChkdsk(v.Letter)
	v.Unmount()
	v.Unplug()
	v.HostCheck()
	v.Done()
	c.Expect(len(problems) == 0, "DiskIO found problems:\n%s", strings.Join(problems, "\n"))
}

func runDiskIOPass(c *harness.Ctx, v *harness.Volume, idx int, args string) string {
	outFile := fmt.Sprintf(`%s\diskio_%d.txt`, hlkGuest, idx)
	if v.FS.Name() == "btrfs" {
		// DiskIO's file takes nearly all the free space by default. Btrfs writes a rewritten block somewhere
		// new (copy-on-write) and frees the old extent only once nothing of it is used, so rewriting such a
		// file runs out of space - "not enough space on the disk", then "data corruption" where those writes
		// failed - as it would under Linux too. A third of the volume leaves room for the copies.
		args += fmt.Sprintf(" /s %dMB", v.Spec.Size/MiB/3)
	}
	cmd := fmt.Sprintf(`cd /d %s && DiskIO.exe /d \\localhost\wldiskio\ %s /t %d /c %s > %s 2>&1`,
		hlkGuest, args, diskioSeconds, diskioScenarios, outFile)
	_, err := c.G.RunInteractive(cmd, false, time.Minute)
	c.Must(err, "starting DiskIO")

	var out string
	for deadline := time.Now().Add(3*diskioSeconds*time.Second + 15*time.Minute); time.Now().Before(deadline); {
		time.Sleep(10 * time.Second)
		out = c.Text(outFile)
		if strings.Contains(out, "Start Test: Butterfly") || strings.Contains(out, "Results:") || strings.Contains(out, "Unhandled Exception") {
			break
		}
	}
	c.PS("Stop-Process -Name DiskIO -Force -ErrorAction SilentlyContinue", time.Minute)
	// the test file of a DiskIO stopped at butterfly seeks stays: the next pass gets the space back
	c.PS(fmt.Sprintf(`for ($i = 0; $i -lt 30; $i++) { Get-ChildItem '%s' -Filter 'testfile_*' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue; if (!(Get-ChildItem '%[1]s' -Filter 'testfile_*' -ErrorAction SilentlyContinue)) { break }; Start-Sleep 1 }`,
		v.Path("dio")), 2*time.Minute)

	how := "ended"
	if strings.Contains(out, "Start Test: Butterfly") {
		how = "stopped at butterfly seeks"
	}
	out = c.Text(outFile)
	passed := strings.Count(out, "Result: Pass")
	failed := diskioFailRE.FindAllString(out, -1)

	var moved int64
	for _, m := range diskioMovedRE.FindAllStringSubmatch(out, -1) {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		moved += n
	}
	var bws []string
	for _, m := range diskioBwRE.FindAllStringSubmatch(out, -1) {
		bws = append(bws, m[1])
	}
	c.Logf("DiskIO (%s, %s): %s, %d passed, %d failure line(s), %d MiB moved; bandwidths (MB/s): %s",
		args, v.Enc.Name(), how, passed, len(failed), moved>>20, strings.Join(bws, ", "))

	if moved < 1<<30 {
		failed = append(failed, fmt.Sprintf("moved only %d bytes", moved))
	}
	if len(failed) > 0 || passed < 5 {
		msg := fmt.Sprintf("%s: %d passed; %s", args, passed, strings.Join(failed[:min(10, len(failed))], " | "))
		if len(failed) == 0 {
			msg += "\n" + report.Tail(out, 2500)
		}
		return msg
	}
	return ""
}
