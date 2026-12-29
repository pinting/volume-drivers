// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "P1",
		Name:  "bench",
		Run:   testBench,
		Bench: true,
		Title: "benchmark (fsbench.exe, median of BENCH_RUNS=3): 384 MiB file unbuffered seq/random and buffered I/O, " +
			"2,000 small files create/enumerate/stat/read/rename/delete on a 960 MiB NVMe disk (BENCH_USB=1: USB); NTFS on " +
			"a plain disk also with BitLocker (XtsAes256); results in <work>/bench_<fs>_<enc>[_usb].json",
	})
}

var (
	benchResult = regexp.MustCompile(`(?m)^\s*RESULT .*$`)
	benchMetric = regexp.MustCompile(`(\w+)=([0-9.]+)`)
)

// runBench runs fsbench.exe on dir and returns the results.
func runBench(c *harness.Ctx, dir string, runs int) map[string]float64 {
	result := c.RunPS(fmt.Sprintf(`& '%s' '%s' %d 2>&1`, c.Tool("fsbench.exe"), dir, runs), 2*time.Hour)
	line := benchResult.FindString(result.Stdout)

	c.Expect(result.Code == 0 && line != "", "fsbench on %s failed (exit %d):\n%s",
		dir, result.Code, report.Tail(result.Stdout+result.Stderr, 3000))

	c.Logf("fsbench %s:\n%s", dir, strings.TrimSpace(result.Stdout))

	metrics := map[string]float64{}

	for _, found := range benchMetric.FindAllStringSubmatch(line, -1) {
		value, err := strconv.ParseFloat(found[2], 64)

		c.Must(err, "fsbench's %s", found[1])

		metrics[found[1]] = value
	}

	return metrics
}

func saveBench(c *harness.Ctx, column string, m map[string]float64) {
	writeResults(c, "bench_"+column+".json", m)
	c.Logf("bench %s: seq W/R %.0f/%.0f MiB/s, rand R QD1/QD32 %.0f/%.0f IOPS, rand W QD1/QD32 %.0f/%.0f IOPS, "+
		"buffered W/R %.0f/%.0f MiB/s, small create/enum/stat/read/rename/delete %.0f/%.0f/%.0f/%.0f/%.0f/%.0f files/s",
		column, m["seq_w_direct"], m["seq_r_direct"], m["rr1_iops"], m["rr32_iops"], m["rw1_iops"], m["rw32_iops"],
		m["buf_seq_w"], m["buf_seq_r"], m["sm_create"], m["sm_enum"], m["sm_stat"], m["sm_read"], m["sm_rename"], m["sm_del"])
}

func writeResults(c *harness.Ctx, name string, results any) {
	path := filepath.Join(c.Env.Work, name)
	text, err := json.MarshalIndent(results, "", "  ")

	c.Must(err, "encoding %s", name)
	c.Must(os.WriteFile(path, text, 0o644), "writing %s", path)
}

func testBench(c *harness.Ctx) {
	runs := harness.GetEnvInt("BENCH_RUNS", 3)
	column := c.FS.Name() + "_" + c.Enc.Name()
	// BENCH_USB=1 uses a USB disk instead, for which Windows has the quick removal policy, like for
	// external disks.
	nvme := os.Getenv("BENCH_USB") != "1"

	if !nvme {
		column += "_usb"
	}

	v := c.NewVolume(harness.VolumeSpec{
		ID:          "p1",
		Size:        benchDisk,
		NVMe:        nvme,
		Label:       "BENCH",
		Preallocate: true,
	})

	saveBench(c, column, runBench(c, v.Letter+":", runs))
	v.Eject()
	c.DoneWith(v.Image)

	if c.FS.Name() != "ntfs" || c.Enc.IsEncrypted() || !nvme {
		return
	}

	benchBitLocker(c, runs)
}

// enableBitLocker encrypts the whole volume rather than only the space in use.
const enableBitLocker = `
$ErrorActionPreference = 'Stop'
$pw = ConvertTo-SecureString 'BenchPass123!' -AsPlainText -Force
Enable-BitLocker -MountPoint {{l}}: -EncryptionMethod XtsAes256 -PasswordProtector -Password $pw -SkipHardwareTest | Out-Null
for ($i = 0; $i -lt 600; $i++) {
    $bv = Get-BitLockerVolume -MountPoint {{l}}:
    if ($bv.VolumeStatus -eq 'FullyEncrypted' -and $bv.EncryptionPercentage -eq 100) { break }
    Start-Sleep 1
}
$bv = Get-BitLockerVolume -MountPoint {{l}}:
if ($bv.VolumeStatus -ne 'FullyEncrypted') { throw "BitLocker: $($bv.VolumeStatus) $($bv.EncryptionPercentage)%" }
"BitLocker: $($bv.EncryptionMethod) $($bv.VolumeStatus)"
`

// benchBitLocker does the same measurements for an NTFS volume with BitLocker.
func benchBitLocker(c *harness.Ctx, runs int) {
	v := c.NewVolume(harness.VolumeSpec{
		ID:          "p1bl",
		Size:        benchDisk,
		NVMe:        true,
		Label:       "BENCHBL",
		Preallocate: true,
	})

	c.MustRunPS(harness.RenderPS(enableBitLocker, map[string]string{"l": v.Letter}), 15*time.Minute)
	saveBench(c, "ntfs_bitlocker", runBench(c, v.Letter+":", runs))
	c.RunPS(fmt.Sprintf(`Disable-BitLocker -MountPoint %s: | Out-Null`, v.Letter), time.Minute)
	v.Unplug()
	c.DoneWith(v.Image)
}
