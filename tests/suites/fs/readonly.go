// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/targets/luks"
	"volume-drivers.test/internal/common/pattern"
)

func init() {
	harness.Register(harness.Test{
		ID:         "F9",
		Name:       "readonly-trim",
		Run:        readonlyTrimFS,
		OnlyEnc:    "luks",
		OnlyEncWhy: "tests WinLUKS --readonly, write-protected containers, and --allow-discards TRIM gating",
		Title:      "read-only mounts (--readonly, write-protected media) leave disk untouched; FS TRIM reaches disk only when discards are allowed (--allow-discards or header flag)",
	})
}

func readonlyTrimFS(c *harness.Ctx) {
	files := image.Files{
		"ro.txt":  []byte("read only\r\n"),
		"big.bin": pattern.Bytes(c.Seed, 14, 3*MiB),
	}
	sums := files.Tree()

	v := c.NewVolume(harness.VolumeSpec{ID: "f9", Size: 256 * MiB})
	putFiles(c, v, files)
	v.Unmount()
	v.Unplug()

	testReadOnlyMounts(c, v, sums)
	testTrimPropagation(c, v, sums)
	v.HostVerify(sums, "System Volume Information", "$RECYCLE.BIN")
	testPersistentAllowDiscardsFlag(c, v)
}

func testReadOnlyMounts(c *harness.Ctx, v *harness.Volume, sums image.Tree) {
	origHash, err := image.FileSHA256(v.Image)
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
		c.Open(fmt.Sprintf("disk%d", diskNum), pw, "--letter "+v.Letter+" "+tc.openArgs)
		c.Expect(strings.Contains(c.Status(), "read-only"), "%s: status does not report read-only", tc.desc)

		out := c.PS(fmt.Sprintf(`Set-Content %[1]s:\new.txt 'x' -ErrorAction SilentlyContinue; Test-Path %[1]s:\new.txt`, v.Letter), 0).Stdout
		c.Expect(strings.Contains(out, "False"), "%s: allowed write to read-only volume", tc.desc)
		for name, wantHash := range sums {
			c.Expect(c.SHA(v.Path(name)) == wantHash, "%s: %s read back wrong", tc.desc, name)
		}
		c.Close(v.Letter + ":")
		c.Detach("f9")

		gotHash, err := image.FileSHA256(v.Image)
		c.Must(err, "hashing container image")
		c.Expect(gotHash == origHash, "%s: read-only container image was modified", tc.desc)
	}
}

func testTrimPropagation(c *harness.Ctx, v *harness.Volume, sums image.Tree) {
	trimmer := c.FS.Caps().Trim
	for _, allow := range []bool{false, true} {
		diskNum := c.Attach("f9", v.Image, harness.DiskOpts{NVMe: true})
		args := "--letter " + v.Letter
		if allow {
			args += " --allow-discards"
		}
		c.Open(fmt.Sprintf("disk%d", diskNum), pw, args)
		st := c.Status()
		c.Expect(strings.Contains(st, "discards") == allow, "status discards mismatch (want %v):\n%s", allow, st)

		bs0, err := c.VM.BlockStats("f9")
		c.Must(err, "block stats")

		c.MustPS(harness.RenderPS(`
$buf = New-Object byte[] 1048576
(New-Object Random 5).NextBytes($buf)
$f = [IO.File]::Create('{{path}}')
for ($i = 0; $i -lt 64; $i++) { $f.Write($buf, 0, $buf.Length) }
$f.Flush($true)
$f.Close()
`, map[string]string{"path": v.Path("trimme.bin")}), 10*time.Minute)

		z0, err := image.ZeroBlocks(v.Image, luks.DataOffset)
		c.Must(err, "counting zero blocks before delete")

		c.MustPS(fmt.Sprintf(`Remove-Item %s`, v.Path("trimme.bin")), 2*time.Minute)

		wait := 45 * time.Second
		if allow && trimmer {
			wait = 2 * time.Minute
		}
		trims := 0
		for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
			time.Sleep(5 * time.Second)
			trims = parseTrimCount(c.Status())
			if allow && trims > 0 {
				time.Sleep(10 * time.Second)
				break
			}
		}

		bs1, err := c.VM.BlockStats("f9")
		c.Must(err, "block stats")
		c.ExpectChkdsk(v.Letter)
		c.Expect(c.SHA(v.Path("big.bin")) == sums["big.bin"], "big.bin damaged by TRIM")
		c.Close(v.Letter + ":")
		c.Detach("f9")

		z1, err := image.ZeroBlocks(v.Image, luks.DataOffset)
		c.Must(err, "counting zero blocks after delete")
		c.Logf("TRIM allow=%v: %d requests passed down, unmaps %d -> %d, zero 4 KiB blocks %d -> %d",
			allow, trims, bs0.UnmapOperations, bs1.UnmapOperations, z0, z1)

		switch {
		case !allow:
			c.Expect(trims == 0, "passed %d TRIM requests down while discards disallowed", trims)
			c.Expect(bs1.UnmapOperations == bs0.UnmapOperations && z1 <= z0,
				"TRIM reached disk while discards disallowed")
		case trimmer:
			c.Expect(trims > 0, "discards allowed but 0 TRIM requests passed down")
			c.Expect(z1-z0 >= 64*MiB/4096/2, "deleted file blocks were not discarded (%d -> %d zero blocks)", z0, z1)
		default:
			c.Logf("%s does not auto-TRIM on delete: skipping block-zeroing check", c.FS.Windows())
		}
	}
}

func testPersistentAllowDiscardsFlag(c *harness.Ctx, v *harness.Volume) {
	c.RewriteHeader(v.Container, func(md map[string]any) {
		luks.Obj(md, "config")["flags"] = []any{"allow-discards"}
	})
	diskNum := c.Attach("f9", v.Image, harness.DiskOpts{})
	c.Open(fmt.Sprintf("disk%d", diskNum), pw, "--letter "+v.Letter)
	c.Expect(strings.Contains(c.Status(), "discards"), "persistent allow-discards LUKS2 header flag was ignored")
	c.Close(v.Letter + ":")
}

var trimsRE = regexp.MustCompile(`(\d+) trims`)

func parseTrimCount(status string) int {
	m := trimsRE.FindStringSubmatch(status)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}
