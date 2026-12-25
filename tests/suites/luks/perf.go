// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L12",
		Name: "perf",
		Run:  testPerformance,
		Title: "performance: throughput through WinLUKS (AES-NI, XTS) compared with the same NVMe disk raw; logged, and a " +
			"failure only below a quarter of the raw speed",
	})
}

const perfPayload = 2 * GiB

var benchmarks = []struct {
	name     string
	mib      int
	blockKiB int
	depth    int
	random   bool
}{
	{name: "sequential 1 MiB QD8", mib: 1024, blockKiB: 1024, depth: 8},
	{name: "random 4 KiB QD1", mib: 128, blockKiB: 4, depth: 1, random: true},
	{name: "random 4 KiB QD32", mib: 512, blockKiB: 4, depth: 32, random: true},
}

// speed is in MB/s.
type speed struct {
	write int
	read  int
}

func testPerformance(c *harness.Ctx) {
	raw := measureRaw(c)
	container := c.CreateContainer("l12", luks.Default(), perfPayload, "")

	c.ProtectHeader(container)

	volume := openWhole(c, "l12", container, harness.DiskOpts{NVMe: true}, "")
	encrypted := measure(c, volume.device)

	volume.close(c)

	var slow []string

	for i, benchmark := range benchmarks {
		without, with := raw[i], encrypted[i]

		c.Logf("%-22s raw: write %5d MB/s, read %5d MB/s | WinLUKS: write %5d MB/s (%d%%), read %5d MB/s (%d%%)",
			benchmark.name, without.write, without.read,
			with.write, 100*with.write/max(without.write, 1), with.read, 100*with.read/max(without.read, 1))

		if with.write*4 < without.write || with.read*4 < without.read {
			slow = append(slow, benchmark.name)
		}
	}

	c.Expect(len(slow) == 0, "WinLUKS is below a quarter of the raw disk's speed: %s", strings.Join(slow, ", "))
}

func measureRaw(c *harness.Ctx) []speed {
	disk := c.Path("l12_raw.img")

	c.Must(image.CreateSparse(disk, perfPayload), "making the raw disk")

	defer os.Remove(disk)

	number := c.Attach("l12r", disk, harness.DiskOpts{NVMe: true})
	speeds := measure(c, fmt.Sprintf(`\\.\PhysicalDrive%d`, number))

	c.Detach("l12r")

	return speeds
}

func measure(c *harness.Ctx, device string) []speed {
	var speeds []speed

	for _, b := range benchmarks {
		out := runBlktest(c, guesttools.BenchArgs(device, b.mib, b.blockKiB, b.depth, b.random), 30*time.Minute)
		write, read, ok := guesttools.ParseBench(out)

		c.Expect(ok, "benchmark %s on %s failed:\n%s", b.name, device, report.Tail(out, 1500))

		speeds = append(speeds, speed{write: write, read: read})
	}

	return speeds
}
