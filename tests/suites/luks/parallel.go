// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L4",
		Name: "parallel",
		Run:  testParallel,
		Title: "parallel stress: four raw volumes (LUKS1/LUKS2, XTS/ESSIV, 512/4096-byte sectors) written at once from many threads, " +
			"with a memory hog; every volume checked against its model in the guest and on the host",
	})
}

const (
	parallelPayload    = 96 * MiB
	parallelEpochs     = 15
	parallelIOs        = 250
	parallelMaxSectors = 256
)

// parallelVolume is one of the volumes that are written to at the same time.
type parallelVolume struct {
	name      string
	container *luks.Container
	seed      uint64
	sector    int
	pid       int
	output    string // path in the guest, as for the other files
	mapFile   string
}

func testParallel(c *harness.Ctx) {
	var volumes []parallelVolume
	var pids []int

	for i, cfg := range []struct {
		format     luks.Format
		diskSector int
	}{
		{format: luks.Default(), diskSector: 512},
		{format: luks.LUKS1("aes-cbc-essiv:sha256", 256, "sha256"), diskSector: 512},
		{format: luks.LUKS2("aes-xts-plain", 256, 4096), diskSector: 4096},
		{format: luks.LUKS2("aes-xts-plain64", 512, 512), diskSector: 512},
	} {
		volume := startParallel(c, fmt.Sprintf("l4%c", 'a'+i), cfg.format, cfg.diskSector, c.Seed*1000+uint64(i))
		volumes = append(volumes, volume)
		pids = append(pids, volume.pid)
	}

	hog := startMemoryHog(c)

	c.WaitPIDs(pids, time.Hour)
	c.Guest.Kill(hog)

	var maps []string

	for _, volume := range volumes {
		out := c.ReadText(volume.output)

		c.Expect(strings.Contains(out, "BLKTEST_OK") && strings.Contains(out, "VERIFY end: ok"), "%s: blktest failed:\n%s",
			volume.name, report.Tail(out, 2000))

		maps = append(maps, c.ReadText(volume.mapFile))
	}

	c.Close("--all")
	c.ExpectNoneOpen("volumes left open")
	c.DetachAll()

	for i, v := range volumes {
		schedule := pattern.NewSchedule(v.seed, parallelPayload, v.sector, parallelIOs, parallelMaxSectors, 0)

		checkOnHost(c, v.container, schedule, parallelEpochs, maps[i])
	}
}

func startParallel(c *harness.Ctx, name string, format luks.Format, diskSector int, seed uint64) parallelVolume {
	container := c.CreatePatternContainer(name, format, parallelPayload, seed)

	c.ProtectHeader(container)

	opened := openWhole(c, name, container, harness.DiskOpts{Sector: diskSector}, "")
	volume := parallelVolume{
		name:      name,
		container: container,
		seed:      seed,
		sector:    getSector(container, diskSector),
		output:    c.Tool(name + "_out.txt"),
		mapFile:   c.Tool(name + "_map.txt"),
	}

	run := guesttools.BlkRun{
		Device:     opened.device,
		Seed:       seed,
		Epochs:     parallelEpochs,
		IOs:        parallelIOs,
		Threads:    8,
		MaxSectors: parallelMaxSectors,
		MapOut:     volume.mapFile,
		Flags:      []string{"--verify-end"},
	}

	volume.pid = c.Spawn(c.Tool("blktest.exe")+" "+run.Args(), volume.output)

	return volume
}

// startMemoryHog takes up most of the free memory. There's no paging file.
func startMemoryHog(c *harness.Ctx) int {
	_, free := c.ReadGuestMemory()
	size := max(256, min(3000, free*3/4))
	output := c.Tool("l4_hog.txt")
	pid := c.Spawn(fmt.Sprintf("%s hog %d 900", c.Tool("fsx.exe"), size), output)

	c.WaitText(output, "HOG holding", time.Minute)
	c.Logf("memory hog: %d MiB of %d MiB free", size, free)

	return pid
}
