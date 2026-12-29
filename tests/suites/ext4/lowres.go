// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"regexp"
	"strconv"
	"time"

	"volume-drivers.test/internal/harness"
	ext4fs "volume-drivers.test/internal/targets/fs/ext4"
	"volume-drivers.test/internal/targets/fs/ext4img"
)

func init() {
	register(harness.Test{
		ID:           "E16",
		Name:         "ext4-lowres",
		Run:          testLowResources,
		LowResources: true,
		Title:        "low-resources simulation on WinExt4 (Driver Verifier fails allocations at random): failures allowed, crashes/leaks/corruption forbidden",
	})
}

const lowresScript = `
$ErrorActionPreference = 'Stop'
function Get-Sha($path) {
    $h = [Security.Cryptography.SHA256]::Create()
    [BitConverter]::ToString($h.ComputeHash([IO.File]::ReadAllBytes($path))).Replace('-', '').ToLower()
}
try { "W=$(Get-Sha '{{l}}:\w.bin')" } catch { "WFAIL: $($_.Exception.Message)" }
$buf = New-Object byte[] 4194304
(New-Object Random {{i}}).NextBytes($buf)
try {
    $stream = New-Object IO.FileStream('{{l}}:\w.bin', 'Create', 'Write', 'None')
    try { $stream.Write($buf, 0, $buf.Length); $stream.Flush($true) } finally { $stream.Dispose() }
    "WRITTEN=$([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($buf)).Replace('-', '').ToLower())"
} catch {
    "WRITEFAIL: $($_.Exception.Message)"
}
`

var (
	lowresReadRE    = regexp.MustCompile(`(?m)^W=([0-9a-f]{64})`)
	lowresWrittenRE = regexp.MustCompile(`(?m)^WRITTEN=([0-9a-f]{64})`)
	lowresGoneRE    = regexp.MustCompile(`WFAIL: .*(Could not find|cannot find)`)
)

func testLowResources(c *harness.Ctx) {
	const rounds = 20

	c.WaitFaults()

	source := prepareSource(c, ext4img.Opts{SmallFiles: 10, NoXattr: true}, "lowres-src")
	d := newDisk(c, "e16", "E16 after low-resources stress", makePartition(c, "e16_lr", source, 128))
	mounted, verified := 0, 0
	flushed := "" // hash of w.bin, if the previous round managed to flush it

	for round := range rounds {
		d.number = c.Attach(d.id, d.path, harness.DiskOpts{NVMe: true})
		d.letter = ext4fs.WaitLetter(c.Guest, d.number, 30*time.Second)

		if d.letter == "" {
			c.Detach(d.id)

			continue
		}

		mounted++

		script := harness.RenderPS(lowresScript, map[string]string{"l": d.letter, "i": strconv.Itoa(round)})
		out := c.RunPS(script, 5*time.Minute).Stdout
		read := findHash(lowresReadRE, out)

		if flushed != "" {
			c.Expect(read == "" || read == flushed,
				"E16 round %d: previously flushed w.bin read back corrupted!\n%s", round, out)

			c.Expect(!lowresGoneRE.MatchString(out), "E16 round %d: previously flushed w.bin vanished!\n%s", round, out)

			if read != "" {
				verified++
			}
		}

		flushed = findHash(lowresWrittenRE, out)

		// Try to dismount normally. This is allowed to fail because of the simulation, in which case the
		// disk just gets detached.
		d.runPS(`fsutil volume dismount {{l}}: 2>&1 | Out-Null`, time.Minute)
		c.Detach(d.id)
		time.Sleep(2 * time.Second)
	}

	c.Logf("E16 low resources: mounted %d/%d, verified %d, deliberate allocation failures: %d", mounted, rounds,
		verified, c.ExpectFaults())

	c.Expect(mounted >= 3 && verified >= 1, "E16: insufficient mounts (%d) or verified writes (%d)", mounted, verified)

	// The disk might have been detached without having been dismounted, so replay the journal. We
	// don't do any other repairs, as these would hide what we're looking for.
	img := d.extract()

	repair(c, img, "-p")
	checkClean(c, img, d.what)
	d.remove(img)
}

// findHash returns the hash in some output, or "".
func findHash(re *regexp.Regexp, out string) string {
	if found := re.FindStringSubmatch(out); found != nil {
		return found[1]
	}

	return ""
}
