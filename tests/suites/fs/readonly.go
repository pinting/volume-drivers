// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:         "F9",
		Name:       "readonly-trim",
		Run:        testReadOnlyTrim,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS --readonly, write-protected containers, and --allow-discards TRIM gating",
		Title:      "read-only mounts (--readonly, write-protected media) leave disk untouched; FS TRIM reaches disk only when discards are allowed (--allow-discards or header flag)",
	})
}

func testReadOnlyTrim(c *harness.Ctx) {
	files := image.Files{
		"ro.txt":  []byte("read only\r\n"),
		"big.bin": pattern.Bytes(c.Seed, 14, 3*MiB),
	}

	sums := files.Hash()

	v := c.NewVolume(harness.VolumeSpec{ID: "f9", Size: 256 * MiB})

	copyFiles(c, v, files)
	v.Eject()

	checkReadOnlyMounts(c, v, sums)
	checkTrim(c, v, sums)
	v.HostVerify(sums)
	checkPersistentFlag(c, v)
}

func checkReadOnlyMounts(c *harness.Ctx, v *harness.Volume, sums image.Tree) {
	origHash, err := image.HashFile(v.Image)

	c.Must(err, "hashing container image")

	cases := []struct {
		desc     string
		diskOpts harness.DiskOpts
		openArgs string
	}{
		{"--readonly", harness.DiskOpts{}, "--readonly"},
		{"write-protected media", harness.DiskOpts{ReadOnly: true}, ""},
	}

	for _, tc := range cases {
		diskNum := c.Attach("f9", v.Image, tc.diskOpts)

		c.Open(fmt.Sprintf("disk%d", diskNum), passphrase, "--letter "+v.Letter+" "+tc.openArgs)
		c.Expect(strings.Contains(c.ReadStatus(), "read-only"), "%s: status does not report read-only", tc.desc)

		script := fmt.Sprintf(`Set-Content %[1]s:\new.txt 'x' -ErrorAction SilentlyContinue; Test-Path %[1]s:\new.txt`, v.Letter)
		out := c.RunPS(script, 0).Stdout

		c.Expect(strings.Contains(out, "False"), "%s: allowed write to read-only volume", tc.desc)

		for name, wantHash := range sums {
			c.Expect(c.HashFile(v.Path(name)) == wantHash, "%s: %s read back wrong", tc.desc, name)
		}

		c.Close(v.Letter + ":")
		c.Detach("f9")

		gotHash, err := image.HashFile(v.Image)

		c.Must(err, "hashing container image")
		c.Expect(gotHash == origHash, "%s: read-only container image was modified", tc.desc)
	}
}

// checkTrim deletes a large file, first with TRIM disabled and then with it enabled, and checks
// what reaches the disk.
func checkTrim(c *harness.Ctx, v *harness.Volume, sums image.Tree) {
	for _, allow := range []bool{false, true} {
		diskNum := c.Attach("f9", v.Image, harness.DiskOpts{NVMe: true})
		args := "--letter " + v.Letter

		if allow {
			args += " --allow-discards"
		}

		c.Open(fmt.Sprintf("disk%d", diskNum), passphrase, args)

		st := c.ReadStatus()

		c.Expect(strings.Contains(st, "discards") == allow, "status discards mismatch (want %v):\n%s", allow, st)

		unmaps, zeros, trims := deleteAndCount(c, v, allow)

		c.ExpectChkdsk(v.Letter)
		c.Expect(c.HashFile(v.Path("big.bin")) == sums["big.bin"], "big.bin damaged by TRIM")
		c.Close(v.Letter + ":")
		c.Detach("f9")

		zeros = countZeroBlocks(c, v) - zeros

		c.Logf("TRIM allow=%v: %d requests passed down, %d unmaps, %d more zero blocks of 4 KiB", allow, trims, unmaps,
			zeros)

		if !allow {
			c.Expect(trims == 0, "passed %d TRIM requests down while discards disallowed", trims)
			c.Expect(unmaps == 0 && zeros <= 0, "TRIM reached disk while discards disallowed")
		} else if c.FS.Caps().Trim { // the others don't do a TRIM for deleted files
			c.Expect(trims > 0, "discards allowed but 0 TRIM requests passed down")
			c.Expect(zeros >= 64*MiB/4096/2, "deleted file blocks were not discarded (%d more zero blocks)", zeros)
		}
	}
}

// deleteAndCount writes 64 MiB, deletes them and waits for the TRIM. It returns how many unmaps
// have reached the disk, how many blocks were zero before the deletion, and how many requests
// WinLUKS has passed on.
func deleteAndCount(c *harness.Ctx, v *harness.Volume, allow bool) (unmaps, zerosBefore int64, trims int) {
	before, err := c.VM.ReadBlockStats("f9")

	c.Must(err, "block stats")
	c.MustRunPS(harness.RenderPS(`
$buf = New-Object byte[] 1048576
(New-Object Random 5).NextBytes($buf)
$f = [IO.File]::Create('{{path}}')
for ($i = 0; $i -lt 64; $i++) { $f.Write($buf, 0, $buf.Length) }
$f.Flush($true)
$f.Close()
`, map[string]string{"path": v.Path("trimme.bin")}), 10*time.Minute)

	zerosBefore = countZeroBlocks(c, v)

	c.MustRunPS(fmt.Sprintf(`Remove-Item %s`, v.Path("trimme.bin")), 2*time.Minute)

	patience := 45 * time.Second

	if allow && c.FS.Caps().Trim {
		patience = 2 * time.Minute
	}

	if wait.Until(patience, 5*time.Second, func() bool {
		trims = luks.ParseTrimCount(c.ReadStatus())

		return trims > 0
	}) {
		time.Sleep(10 * time.Second) // wait for any others

		trims = luks.ParseTrimCount(c.ReadStatus())
	}

	after, err := c.VM.ReadBlockStats("f9")

	c.Must(err, "block stats")

	return after.UnmapOperations - before.UnmapOperations, zerosBefore, trims
}

func countZeroBlocks(c *harness.Ctx, v *harness.Volume) int64 {
	n, err := image.CountZeroBlocks(v.Image, luks.DataOffset)

	c.Must(err, "counting zero blocks")

	return int64(n)
}

func checkPersistentFlag(c *harness.Ctx, v *harness.Volume) {
	c.RewriteHeader(v.Container, func(md map[string]any) {
		luks.GetObject(md, "config")["flags"] = []any{"allow-discards"}
	})

	diskNum := c.Attach("f9", v.Image, harness.DiskOpts{})

	c.Open(fmt.Sprintf("disk%d", diskNum), passphrase, "--letter "+v.Letter)
	c.Expect(strings.Contains(c.ReadStatus(), "discards"), "persistent allow-discards LUKS2 header flag was ignored")
	c.Close(v.Letter + ":")
}
