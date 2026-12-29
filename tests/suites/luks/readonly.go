// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package luks

import (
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
		ID:   "L9",
		Name: "readonly-trim",
		Run:  testReadOnlyTrim,
		Title: "read-only (--readonly and write-protected media) refuses raw writes and leaves the disk unchanged; TRIM is " +
			"refused unless allowed (--allow-discards or the header's persistent flag), and translated to the right ciphertext range",
	})
}

const readOnlyPayload = 128 * MiB

func testReadOnlyTrim(c *harness.Ctx) {
	container := checkReadOnly(c, c.Seed+9)

	checkTrimRefused(c, c.Seed+10)
	checkTrimAllowed(c, c.Seed+11)

	// Set the persistent flag allow-discards in the LUKS2 header.
	c.RewriteHeader(container, func(metadata map[string]any) {
		luks.GetObject(metadata, "config")["flags"] = []any{"allow-discards"}
	})

	volume := openWhole(c, "l9", container, harness.DiskOpts{NVMe: true}, "")
	status := c.ReadStatus()

	c.Expect(strings.Contains(status, "discards"), "the header's persistent allow-discards flag was ignored:\n%s", report.Tail(status, 1000))
	volume.close(c)
}

// checkReadOnly checks both types of read-only volumes, and returns the container, which hasn't
// been changed.
func checkReadOnly(c *harness.Ctx, seed uint64) *luks.Container {
	container := c.CreatePatternContainer("l9", luks.Default(), readOnlyPayload, seed)

	c.ProtectHeader(container)

	before := hashImage(c, container.Path)

	for _, kind := range []struct {
		what string
		opts harness.DiskOpts
		args string
	}{
		{what: "--readonly", args: "--readonly"},
		{what: "write-protected media", opts: harness.DiskOpts{ReadOnly: true}},
	} {
		volume := openWhole(c, "l9", container, kind.opts, kind.args)

		c.Expect(strings.Contains(c.ReadStatus(), "read-only"), "%s: status doesn't show read-only", kind.what)

		out := runBlktest(c, guesttools.RegionArgs(volume.device, seed, 5, "write", MiB, 64<<10), 5*time.Minute)

		c.Expect(!strings.Contains(out, "BLKTEST_OK"), "%s: a raw write to the read-only volume succeeded:\n%s", kind.what, out)
		checkContent(c, kind.what, volume.device, seed, readOnlyPayload)
		volume.close(c)
		c.Detach("l9")
		c.Expect(hashImage(c, container.Path) == before, "%s: the container changed", kind.what)
	}

	return container
}

func hashImage(c *harness.Ctx, path string) string {
	hash, err := image.HashFile(path)

	c.Must(err, "hashing %s", path)

	return hash
}
