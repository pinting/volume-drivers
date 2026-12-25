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
		Run:   bench,
		Bench: true,
		Title: "benchmark (fsbench.exe, median of BENCH_RUNS=3): 384 MiB file unbuffered seq/random and buffered I/O, " +
			"2,000 small files create/enumerate/stat/read/rename/delete on a 960 MiB NVMe disk (BENCH_USB=1: USB); NTFS on " +
			"a plain disk also with BitLocker (XtsAes256); results in <work>/bench_<fs>_<enc>[_usb].json",
	})
}

var benchKV = regexp.MustCompile(`(\w+)=([0-9.]+)`)

// benchRun runs fsbench.exe on dir and returns its metrics.
func benchRun(c *harness.Ctx, dir string, runs int) map[string]float64 {
	r := c.RunPS(fmt.Sprintf(`& '%s' '%s' %d 2>&1`, c.Tool("fsbench.exe"), dir, runs), 2*time.Hour)
	out := r.Stdout
	var line string

	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "RESULT ") {
			line = l
		}
	}

	if r.Code != 0 || line == "" {
		c.Fatalf("fsbench on %s failed (exit %d):\n%s", dir, r.Code, report.Tail(out+r.Stderr, 3000))
	}

	c.Logf("fsbench %s:\n%s", dir, strings.TrimSpace(out))

	m := map[string]float64{}

	for _, kv := range benchKV.FindAllStringSubmatch(line, -1) {
		f, err := strconv.ParseFloat(kv[2], 64)

		c.Must(err, "fsbench's %s", kv[1])

		m[kv[1]] = f
	}

	return m
}

func benchSave(c *harness.Ctx, column string, m map[string]float64) {
	b, _ := json.MarshalIndent(m, "", "  ")
	p := filepath.Join(c.Env.Work, "bench_"+column+".json")

	c.Must(os.WriteFile(p, b, 0o644), "writing %s", p)
	c.Logf("bench %s: seq W/R %.0f/%.0f MiB/s, rand R QD1/QD32 %.0f/%.0f IOPS, rand W QD1/QD32 %.0f/%.0f IOPS, "+
		"buffered W/R %.0f/%.0f MiB/s, small create/enum/stat/read/rename/delete %.0f/%.0f/%.0f/%.0f/%.0f/%.0f files/s",
		column, m["seq_w_direct"], m["seq_r_direct"], m["rr1_iops"], m["rr32_iops"], m["rw1_iops"], m["rw32_iops"],
		m["buf_seq_w"], m["buf_seq_r"], m["sm_create"], m["sm_enum"], m["sm_stat"], m["sm_read"], m["sm_rename"], m["sm_del"])
}

func bench(c *harness.Ctx) {
	runs := harness.GetEnvInt("BENCH_RUNS", 3)
	column := c.FS.Name() + "_" + c.Enc.Name()
	// BENCH_USB=1: a USB disk instead (Windows' quick-removal policy, as external disks get)
	nvme := os.Getenv("BENCH_USB") != "1"

	if !nvme {
		column += "_usb"
	}

	v := c.NewVolume(harness.VolumeSpec{ID: "p1", Size: benchDisk, NVMe: nvme, Label: "BENCH", Preallocate: true})

	benchSave(c, column, benchRun(c, v.Letter+":", runs))
	v.Eject()
	c.DoneWith(v.Image)

	if c.FS.Name() != "ntfs" || c.Enc.IsEncrypted() || !nvme {
		return
	}

	// the same NTFS volume under BitLocker, fully encrypted (not used-space-only)
	bl := c.NewVolume(harness.VolumeSpec{ID: "p1bl", Size: benchDisk, NVMe: true, Label: "BENCHBL", Preallocate: true})

	c.MustRunPS(fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$pw = ConvertTo-SecureString 'BenchPass123!' -AsPlainText -Force
Enable-BitLocker -MountPoint %[1]s: -EncryptionMethod XtsAes256 -PasswordProtector -Password $pw -SkipHardwareTest | Out-Null
for ($i = 0; $i -lt 600; $i++) {
    $bv = Get-BitLockerVolume -MountPoint %[1]s:
    if ($bv.VolumeStatus -eq 'FullyEncrypted' -and $bv.EncryptionPercentage -eq 100) { break }
    Start-Sleep 1
}
$bv = Get-BitLockerVolume -MountPoint %[1]s:
if ($bv.VolumeStatus -ne 'FullyEncrypted') { throw "BitLocker: $($bv.VolumeStatus) $($bv.EncryptionPercentage)%%" }
"BitLocker: $($bv.EncryptionMethod) $($bv.VolumeStatus)"
`, bl.Letter), 15*time.Minute)

	benchSave(c, "ntfs_bitlocker", benchRun(c, bl.Letter+":", runs))
	c.RunPS(fmt.Sprintf(`Disable-BitLocker -MountPoint %s: | Out-Null`, bl.Letter), time.Minute)
	bl.Unplug()
	c.DoneWith(bl.Image)
}
