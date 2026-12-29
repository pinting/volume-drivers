// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

// variant is a container with a specific type of header.
type variant struct {
	name    string
	edit    func(path string) error
	refused string // reason why it can't be opened, or "" if it can
}

var variants = []variant{
	{
		name: "good",
		edit: func(string) error { return nil },
	},
	{
		name:    "reencrypt",
		edit:    startReencryption,
		refused: "reencryption in progress",
	},
	{
		name:    "serpent",
		edit:    setMetadata("serpent-xts-plain64", "segments", "0", "encryption"),
		refused: "serpent cipher",
	},
	{
		name: "integrity",
		edit: setMetadata(map[string]any{
			"type":               "hmac(sha256)",
			"journal_encryption": "none",
			"journal_integrity":  "none",
		}, "segments", "0", "integrity"),
		refused: "dm-integrity",
	},
	{
		name:    "future",
		edit:    setMetadata(map[string]any{"mandatory": []any{"future-feature"}}, "config", "requirements"),
		refused: "unknown mandatory requirement",
	},
	{
		name: "badprimary",
		edit: func(path string) error { return luks.Corrupt(path, 0, 8) },
	},
	{
		name:    "badboth",
		edit:    damageBothHeaders,
		refused: "both headers damaged",
	},
	{
		name:    "wiped",
		edit:    func(path string) error { return luks.Wipe(path, 0, luks.DataOffset) },
		refused: "no header",
	},
	// mkfs.exfat doesn't overwrite the second header
	{
		name:    "reformatted",
		edit:    func(path string) error { return image.WriteAt(path, 0, []byte("\xeb\x76\x90EXFAT   ")) },
		refused: "another file system now, only the second header left",
	},
}

func startReencryption(path string) error {
	args := []string{"reencrypt", "--init-only", "--key-slot", "0", "--key-file", "-"}

	return luks.Cryptsetup([]byte(passphrase), slices.Concat(args, luks.FastKDF, []string{path})...)
}

// setMetadata returns a function that sets a value in the JSON of a LUKS2 header.
func setMetadata(value any, path ...string) func(string) error {
	last := len(path) - 1

	return func(image string) error {
		return luks.RewriteJSON(image, func(metadata map[string]any) {
			luks.GetObject(metadata, path[:last]...)[path[last]] = value
		})
	}
}

func damageBothHeaders(path string) error {
	size, err := luks.ReadHeaderSize(path)

	if err != nil {
		return err
	}

	return errors.Join(luks.Corrupt(path, 0, 8), luks.Corrupt(path, size, 8))
}

// variantDisk is a disk with a GPT partition for the container of each variant.
type variantDisk struct {
	number int
}

func (d variantDisk) getPartition(name string) string {
	i := slices.IndexFunc(variants, func(v variant) bool { return v.name == name })

	return fmt.Sprintf("disk%dp%d", d.number, i+1)
}

func createVariants(c *harness.Ctx, base *luks.Container) variantDisk {
	var parts []image.Part

	size := base.TotalSize()

	for _, v := range variants {
		path := c.Path("l2_" + v.name + ".luks")

		c.Must(image.CopyRegion(base.Path, 0, path, 0, size, true), "copying the container")
		c.Must(v.edit(path), "making the %s variant", v.name)

		parts = append(parts, image.Part{Source: path, Size: size, GPT: "8300"})
	}

	disk := c.Path("l2_gpt.img")
	offsets, err := image.CreateGPTDisk(disk, parts, size*int64(len(parts))+4*MiB)

	c.Must(err, "making the GPT disk")

	for i, v := range variants {
		c.Protect("l2 "+v.name, disk, offsets[i], luks.DataOffset)

		_ = os.Remove(parts[i].Source)
	}

	return variantDisk{number: c.Attach("l2", disk, harness.DiskOpts{})}
}

// checkBadHeaders checks that containers which can't be opened are refused with exit code 3, and
// that the reason is in the log.
func checkBadHeaders(c *harness.Ctx, disk variantDisk) {
	for _, v := range variants {
		if v.refused == "" {
			continue
		}

		out := c.OpenExpecting(disk.getPartition(v.name), passphrase, "--no-letter", 3)

		c.Logf("%s: refused: %s", v.refused, getLastLine(out))
	}
}

// checkGoodHeaders reads the correct data using a normal header, using only the secondary header
// (which the driver has to find at its own offset), and using a detached header (where the header
// area on the device contains zeroes).
func checkGoodHeaders(c *harness.Ctx, disk variantDisk, seed uint64) {
	for _, way := range []struct {
		what    string
		variant string
		args    string
		status  string
	}{
		{what: "the header", variant: "good"},
		{what: "the secondary header", variant: "badprimary"},
		{what: "a detached header", variant: "wiped", args: "--header " + c.Tool("l2_header.img"), status: "detached-header"},
	} {
		volume := openDevice(c, disk.getPartition(way.variant), way.args)

		checkContent(c, "opened through "+way.what, volume.device, seed, unlockPayload)
		c.Expect(strings.Contains(c.ReadStatus(), way.status), "status doesn't show %s", way.what)
		volume.close(c)
	}
}
