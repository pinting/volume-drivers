// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/guesttools"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L3",
		Name: "raw-oracle",
		Run:  testRawOracle,
		Title: "raw block oracle: blktest on every cipher, sector size and layout (whole disk, GPT, MBR, 4Kn); edges, odd " +
			"buffers, big transfers; decrypted by cryptsetup and compared with the model",
	})
}

const (
	oraclePayload = 64 * MiB
	oracleEpochs  = 10
	oracleIOs     = 200
)

type oracleConfig struct {
	name       string
	format     luks.Format
	diskSector int    // 0 means 512
	layout     string // gpt, mbr, or "" if the container is the whole disk
	maxSectors int
	threads    int
}

var oracleConfigs = []oracleConfig{
	{
		name:       "l2-xts512-4k",
		format:     luks.LUKS2("aes-xts-plain64", 512, 4096),
		maxSectors: 512,
		threads:    8,
	},
	{
		name:       "l2-xts256-512",
		format:     luks.LUKS2("aes-xts-plain64", 256, 512),
		maxSectors: 4096,
		threads:    16,
	},
	// AES-192 is only tested with CBC. Without AF_ALG cryptsetup uses OpenSSL, which doesn't support
	// XTS with AES-192. This is covered by the test vectors on the host.
	{
		name:       "l2-essiv192-4k-4kn",
		format:     luks.LUKS2("aes-cbc-essiv:sha256", 192, 4096),
		diskSector: 4096,
		maxSectors: 256,
		threads:    8,
	},
	{
		name:       "l2-xts512-512-on-4kn",
		format:     luks.LUKS2("aes-xts-plain64", 512, 512),
		diskSector: 4096,
		maxSectors: 256,
		threads:    8,
	},
	{
		name:       "l2-essiv-4k-gpt",
		format:     luks.LUKS2("aes-cbc-essiv:sha256", 256, 4096),
		layout:     "gpt",
		maxSectors: 128,
		threads:    8,
	},
	{
		name:       "l2-xtsplain-4k",
		format:     luks.LUKS2("aes-xts-plain", 512, 4096),
		maxSectors: 128,
		threads:    8,
	},
	{
		name:       "l2-cbcplain64-2k",
		format:     luks.LUKS2("aes-cbc-plain64", 128, 2048),
		maxSectors: 128,
		threads:    8,
	},
	{
		name:       "l1-xts512-mbr",
		format:     luks.LUKS1("aes-xts-plain64", 512, "sha512"),
		layout:     "mbr",
		maxSectors: 1024,
		threads:    8,
	},
	{
		name:       "l1-essiv",
		format:     luks.LUKS1("aes-cbc-essiv:sha256", 256, "sha256"),
		maxSectors: 128,
		threads:    8,
	},
	{
		name:       "l1-cbcplain",
		format:     luks.LUKS1("aes-cbc-plain", 256, "sha1"),
		maxSectors: 64,
		threads:    4,
	},
	{
		name:       "l1-xtsplain-256",
		format:     luks.LUKS1("aes-xts-plain", 256, "sha256"),
		maxSectors: 64,
		threads:    4,
	},
}

var (
	oddBuffer   = regexp.MustCompile(`off alignment: (exact|refused)`)
	bigTransfer = regexp.MustCompile(`MiB transfer at \d+ \(not aligned to it\): exact`)
)

func testRawOracle(c *harness.Ctx) {
	for i, cfg := range oracleConfigs {
		runOracle(c, cfg, fmt.Sprintf("l3%d", i), c.Seed*100+uint64(i))
	}
}

func runOracle(c *harness.Ctx, cfg oracleConfig, id string, seed uint64) {
	c.Logf("L3 %s", cfg.name)

	container := c.CreatePatternContainer(id, cfg.format, oraclePayload, seed)
	disk, offset := layOut(c, container, cfg.layout)

	c.Protect(cfg.name, disk, offset, luks.DataOffset)

	device := fmt.Sprintf("disk%d", c.Attach(id, disk, harness.DiskOpts{Sector: cfg.diskSector}))

	if cfg.layout != "" {
		device += "p1"
	}

	sector := getSector(container, cfg.diskSector)
	mapText := writeAndCheck(c, cfg, openDevice(c, device, ""), sector, seed)

	c.Detach(id)

	if disk != container.Path {
		c.Must(image.CopyRegion(disk, offset, container.Path, 0, container.TotalSize(), false), "copying the container out")
	}

	// checkEdges has restored the last sector after writing to it, so the contents are unchanged.
	schedule := pattern.NewSchedule(seed, oraclePayload, sector, oracleIOs, cfg.maxSectors, 0)

	checkOnHost(c, container, schedule, oracleEpochs, mapText)
	c.DoneWith(disk)

	_ = os.Remove(container.Path)
}

// layOut copies a container to a disk with this layout, and returns the disk and the offset of the
// container on it.
func layOut(c *harness.Ctx, container *luks.Container, layout string) (string, int64) {
	if layout == "" {
		return container.Path, 0
	}

	disk := c.Path("l3_disk.img")
	size := container.TotalSize()
	parts := []image.Part{{Source: container.Path, Size: size, GPT: "8300", MBR: 0x83}}

	if layout == "gpt" {
		offsets, err := image.CreateGPTDisk(disk, parts, size+4*MiB)

		c.Must(err, "making the GPT disk")

		return disk, offsets[0]
	}

	offsets, err := image.CreateMBRDisk(disk, parts, size+2*MiB, 512)

	c.Must(err, "making the MBR disk")

	return disk, offsets[0]
}

// writeAndCheck runs blktest on a volume and closes it. It returns blktest's map of what's in each
// unit.
func writeAndCheck(c *harness.Ctx, cfg oracleConfig, volume openVolume, sector int, seed uint64) string {
	status := c.ReadStatus()

	c.Expect(strings.Contains(status, fmt.Sprintf("%d-byte sectors", sector)), "%s: the volume should have %d-byte sectors:\n%s",
		cfg.name, sector, status)

	mapFile := c.Tool("l3_map.txt")

	mustRunBlktest(c, cfg.name, guesttools.BlkRun{
		Device:     volume.device,
		Seed:       seed,
		Epochs:     oracleEpochs,
		IOs:        oracleIOs,
		Threads:    cfg.threads,
		MaxSectors: cfg.maxSectors,
		MapOut:     mapFile,
		Flags:      guesttools.DefaultVerify,
	})

	out := checkEdges(c, cfg.name, volume.device)
	var odd []string

	for _, found := range oddBuffer.FindAllStringSubmatch(out, -1) {
		odd = append(odd, found[1])
	}

	slices.Sort(odd)

	c.Logf("%s: edges fine; odd-address buffers %s, %d big transfer(s) exact", cfg.name,
		strings.Join(slices.Compact(odd), "/"), len(bigTransfer.FindAllString(out, -1)))

	mapText := c.ReadText(mapFile)

	volume.close(c)

	return mapText
}
