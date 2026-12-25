// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/suites/fs"
)

func init() {
	register(harness.Test{
		ID:    "B11",
		Name:  "btrfs-compression",
		Run:   testCompression,
		Title: "compression when the free space is in small pieces, compression by the property alone, and FSCTL_GET_RETRIEVAL_POINTERS; Linux reads it all",
	})
}

const setCompressionScript = `
New-Item -ItemType Directory '{{l}}:\fsx' | Out-Null
& C:\opt\bin\btrfs.exe property set '{{l}}:\fsx' compression zstd
if ($LASTEXITCODE) { throw 'setting the property failed' }`

// testCompression writes into free space that's all in 128 KiB pieces, without a chunk left to allocate: each part
// needs one piece, not the whole write one run (flag). By the btrfs.compression property alone, the file is compressed,
// although its first 128 KiB isn't compressible (prop). The retrieval pointers of a compressed file and of a fragmented
// one hold together. Then fsx in a compressed folder.
func testCompression(c *harness.Ctx) {
	for _, mode := range []string{"flag", "prop"} {
		v := c.NewVolume(harness.VolumeSpec{ID: "b11" + mode[:1], Size: 512 * mib})
		out := runTool(c, "fragcomp", v.Letter+": "+mode)

		c.Logf("B11 %s: %s", mode, strings.TrimSpace(findField(out, `(FRAGCOMP files=.*)`)))
		runTool(c, "rpointers", v.Path(`packed\big.bin`))
		runTool(c, "rpointers", v.Path(`frag\000001`))

		if mode == "flag" {
			c.MustRunPS(renderPS(setCompressionScript, v.Letter), time.Minute)
			fs.RunSmallFsx(c, v.Path("fsx"))
			fs.RunFsx(c, v.Path(`fsx\large.bin`), c.Seed, 10000, 4*mib)
		}

		verifyVolume(c, v, c.HashGuestTree(v.Letter+`:\`), "B11 "+mode)
	}
}
