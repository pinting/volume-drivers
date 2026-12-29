// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:   "L11",
		Name: "big-disk",
		Run:  testBigDisk,
		Title: "disks bigger than 2 TiB: data around byte 4 GiB, around sector 2^32 and at the end of a 3 TiB volume is " +
			"encrypted as cryptsetup does; data the host encrypted far out reads back; IV wrap warning for -plain",
	})
}

const bigPayload = 3 * TiB

type bigConfig struct {
	name       string
	format     luks.Format
	diskSector int // 0 means 512
}

var bigConfigs = []bigConfig{
	{name: "l2-xts512-4k", format: luks.LUKS2("aes-xts-plain64", 512, 4096)},
	{name: "l2-xts256-512", format: luks.LUKS2("aes-xts-plain64", 256, 512)},
	{name: "l2-essiv-4k-4kn", format: luks.LUKS2("aes-cbc-essiv:sha256", 256, 4096), diskSector: 4096},
	{name: "l2-xtsplain-4k", format: luks.LUKS2("aes-xts-plain", 512, 4096)}, // the IV only has 32 bits and wraps at 2 TiB, as in dm-crypt
	{name: "l1-xts512", format: luks.LUKS1("aes-xts-plain64", 512, "sha256")},
}

func testBigDisk(c *harness.Ctx) {
	for i, cfg := range bigConfigs {
		checkOracle(c, cfg, c.Seed+2000+uint64(i))
	}

	c.Logf("oracle: the host's decryption agrees with cryptsetup on every configuration")

	for i, cfg := range bigConfigs {
		runBigDisk(c, cfg, c.Seed*100+20+uint64(i))
	}
}

// checkOracle checks the host's own decryption, which the test relies on. For images encrypted by
// cryptsetup it has to return the plaintext, and something else if the location is wrong.
func checkOracle(c *harness.Ctx, cfg bigConfig, seed uint64) {
	const size = 8 * MiB

	container := c.CreatePatternContainer("l11_oracle", cfg.format, size, seed)

	defer os.Remove(container.Path)

	source := patternSource{seed: seed}

	for _, r := range []region{
		{offset: 0, size: 64 << 10},
		{offset: 3 * MiB, size: 128 << 10},
		{offset: size - 64<<10, size: 64 << 10},
	} {
		c.Expect(bytes.Equal(decryptRegion(c, container, r, 0), source.generate(r)),
			"oracle: the host's decryption disagrees with cryptsetup on %s at %d", cfg.name, r.offset)
	}

	sector := int64(container.Sector)
	shifted := decryptRegion(c, container, region{size: 64 << 10}, sector)

	c.Expect(!bytes.Equal(shifted, source.generate(region{offset: sector, size: 64 << 10})),
		"oracle: blind on %s (wrong IVs still decrypt)", cfg.name)
}

func decryptRegion(c *harness.Ctx, container *luks.Container, r region, shift int64) []byte {
	plain, err := container.DecryptRegion(r.offset, r.size, "", shift)

	c.Must(err, "decrypting")

	return plain
}

func runBigDisk(c *harness.Ctx, cfg bigConfig, seed uint64) {
	container := c.CreateContainer("l11", cfg.format, bigPayload, "")

	c.ProtectHeader(container)

	// Test reading independently of writing, by having the host write data at a large offset first.
	far := region{offset: 2*TiB + 512*GiB, size: 256 << 10}
	fromHost := patternSource{seed: seed + 1}

	c.Must(container.EncryptRegion(far.offset, fromHost.generate(far)), "encrypting far out")

	volume := openWhole(c, "l11", container, harness.DiskOpts{Sector: cfg.diskSector}, "")

	if cfg.format.PlainIVs() {
		c.Expect(strings.Contains(volume.output, "repeats its IVs every 2 TiB"),
			"%s: no warning about the IVs that repeat past 2 TiB:\n%s", cfg.name, volume.output)
	}

	status := c.ReadStatus()

	c.Expect(strings.Contains(status, fmt.Sprintf("(%d bytes", int64(bigPayload))), "%s: the volume should be %d bytes:\n%s",
		cfg.name, int64(bigPayload), status)

	checkRegion(c, cfg.name+": data the host encrypted", volume.device, fromHost, far)

	written := patternSource{seed: seed, generation: 3}
	regions := listBigRegions(int64(container.Sector))

	for _, r := range regions {
		writeRegion(c, cfg.name, volume.device, written, r)
		checkRegion(c, cfg.name, volume.device, written, r)
	}

	checkEdges(c, cfg.name, volume.device)
	volume.close(c)
	c.Detach("l11")
	c.Expect(bytes.Equal(decryptRegion(c, container, far, 0), fromHost.generate(far)), "%s: the host's data far out changed", cfg.name)

	for _, r := range regions {
		checkEncrypted(c, cfg.name, container, written, r)
	}

	c.DoneWith(container.Path)
}

// listBigRegions returns the places where a number could overflow, rounded down to the sector size.
func listBigRegions(sector int64) []region {
	const twoTiB = int64(1) << 41 // 2^32 units of 512 bytes

	regions := []region{
		{offset: 0, size: 64 << 10},
		{offset: 4*GiB - 32<<10, size: 64 << 10},
		{offset: twoTiB - 64<<10, size: 128 << 10},
		{offset: twoTiB + 5*MiB, size: 64 << 10},
		{offset: bigPayload - MiB, size: MiB},
	}

	for i := range regions {
		regions[i].offset -= regions[i].offset % sector
	}

	return regions
}

func checkEncrypted(c *harness.Ctx, what string, container *luks.Container, source patternSource, r region) {
	got, want := decryptRegion(c, container, r, 0), source.generate(r)

	for i := int64(0); i < r.size; i += 512 {
		c.Expect(bytes.Equal(got[i:i+512], want[i:i+512]),
			"%s: region %d+%d isn't encrypted as cryptsetup would: first bad unit at byte %d (512-byte unit %d)",
			what, r.offset, r.size, r.offset+i, (r.offset+i)/512)
	}
}
