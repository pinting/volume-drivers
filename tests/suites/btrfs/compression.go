// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package btrfs

import (
	"os"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	btrfsfs "volume-drivers.test/internal/targets/fs/btrfs"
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
& C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe property set '{{l}}:\fsx' compression zstd
if ($LASTEXITCODE) { throw 'setting the property failed' }`

// testCompression fragments the free space into pieces of 128 KiB, without any room for another
// chunk, and writes to it. This has to work, as each part of the write only needs one piece rather
// than the whole write needing contiguous space (flag). A file with only the btrfs.compression
// property has to be compressed, even though its first 128 KiB aren't compressible (prop). The
// retrieval pointers of a compressed file and a fragmented one have to be consistent. Finally it
// runs fsx in a compressed directory.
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

	for _, method := range []string{"zstd", "lzo"} {
		checkCompressionFeature(c, method)
	}
}

const writeSmallScript = `
New-Item -ItemType Directory '{{l}}:\small' | Out-Null
& C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe property set '{{l}}:\small' compression {{method}}
if ($LASTEXITCODE) { throw 'setting the property failed' }
[IO.File]::WriteAllText('{{l}}:\small\a.txt', 'compress me ' * 100)`

// checkCompressionFeature checks that the superblock mentions the compression if it was only used
// for a file that's small enough to be part of the metadata. Older versions of Linux would
// otherwise mount a filesystem that they can't read.
func checkCompressionFeature(c *harness.Ctx, method string) {
	v := c.NewVolume(harness.VolumeSpec{ID: "b11" + method, Size: 256 * mib})

	c.MustRunPS(renderPS(writeSmallScript, v.Letter, "method", method), time.Minute)

	want := c.HashGuestTree(v.Letter + `:\`)

	v.Eject()

	img := v.ExtractImage()

	defer os.Remove(img)

	features, err := btrfsfs.ReadFeatures(img)

	c.Must(err, "reading the features")
	c.Expect(strings.Contains(features, "COMPRESS_"+strings.ToUpper(method)+" "),
		"B11 %s: the features don't mention the compression: %s", method, features)
	v.LastVerify(want)
}
