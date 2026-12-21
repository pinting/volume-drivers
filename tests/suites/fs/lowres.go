// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"regexp"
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
		ID:           "F17",
		Name:         "lowres",
		Run:          lowres,
		OnlyEnc:      "luks",
		OnlyEncWhy:   "tests WinLUKS under Driver Verifier low-resources simulation",
		LowResources: true,
		Title:        "low-resources simulation (Driver Verifier fails allocations at random): open/write/verify/forced-close loops; failures allowed, crashes/leaks/corruption forbidden",
	})
}

var (
	lowresFailRE = regexp.MustCompile(`(?m)^(XFAIL|WFAIL|WRITEFAIL): (.*)$`)
	lowresGoneRE = regexp.MustCompile(`WFAIL: .*(Could not find|cannot find)`)
	// the write's last attempt found the volume read-only, after a first that failed for want of memory
	lowresReadOnlyRE = regexp.MustCompile(`(?s)WRITEFAIL: [^\n]*write protected.*\(first: [^\n]*Insufficient system resources`)
)

const lowresRoundPS = `
$ErrorActionPreference = 'Stop'
function Get-Sha($path) {
    $h = [Security.Cryptography.SHA256]::Create()
    [BitConverter]::ToString($h.ComputeHash([IO.File]::ReadAllBytes($path))).Replace('-', '').ToLower()
}
# failures are allowed: each step is tried a few times (the mount takes the most memory)
function Attempt($name, $step) {
    for ($k = 1; ; $k++) {
        try { & $step; return } catch {
            $m = "$($_.Exception.Message)"; if ($k -eq 1) { $first = $m }
            if ($k -eq 8 -or $m -match 'ould not find file') { if ($k -gt 1 -and $first -ne $m) { "${name}: $m (first: $first)" } else { "${name}: $m" }; return }
        }
    }
}
for ($k = 0; $k -lt 60 -and -not [IO.Directory]::Exists('{{l}}:\'); $k++) { Start-Sleep -Milliseconds 50 }
Attempt 'XFAIL' { "X=$(Get-Sha '{{l}}:\x.bin')" }
Attempt 'WFAIL' { "W=$(Get-Sha '{{l}}:\w.bin')" }
$buf = New-Object byte[] 4194304
(New-Object Random {{i}}).NextBytes($buf)
Attempt 'WRITEFAIL' {
    $fs = New-Object IO.FileStream('{{l}}:\w.bin', 'Create', 'Write', 'None')
    try { $fs.Write($buf, 0, $buf.Length); $fs.Flush($true) } finally { $fs.Dispose() }
    "WRITTEN=$([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($buf)).Replace('-', '').ToLower())"
}
`

var lowresHashRE = regexp.MustCompile(`(?m)^(X|W|WRITTEN)=([0-9a-f]{64})`)

// lowresRound runs lowresRoundPS; returns the hashes it printed (by name; none for what failed).
func lowresRound(l *lowresContainer, seed int) (hashes map[string]string, out string) {
	out = l.c.PS(harness.RenderPS(lowresRoundPS, map[string]string{"l": l.letter, "i": fmt.Sprint(seed)}), 5*time.Minute).Stdout
	hashes = map[string]string{}
	for _, m := range lowresHashRE.FindAllStringSubmatch(out, -1) {
		hashes[m[1]] = m[2]
	}
	return hashes, out
}

func lowres(c *harness.Ctx) {
	c.WaitFaults()

	files := hostFiles(c, image.Files{"x.bin": pattern.Bytes(1, 1, 1<<20)})
	hashX := files.Tree()["x.bin"]
	l := newLowresContainer(c, "lowres", c.FSContainer("lowres", luks.Default(), 128*MiB, c.FS, files))

	const rounds = 60
	opened, forced, verified := 0, 0, 0
	flushed := "" // w.bin's hash, as the last round that got it onto the disk wrote it
	// check compares what a round read with what must be there
	check := func(when string, got map[string]string, out string) {
		c.Expect(got["X"] == "" || got["X"] == hashX, "x.bin corrupted under low resources (%s)\n%s", when, out)
		if flushed == "" {
			return
		}
		c.Expect(got["W"] == "" || got["W"] == flushed, "flushed w.bin read back wrong (%s)\n%s", when, out)
		c.Expect(!lowresGoneRE.MatchString(out), "flushed w.bin disappeared after reopen (%s)\n%s", when, out)
		if got["W"] != "" {
			verified++
		}
	}

	for round := 0; round < rounds; round++ {
		if err := l.open(); err != nil {
			l.failures.add("open", err.Error())
			c.Expect(!strings.Contains(err.Error(), "in use") || !l.noneOpen(),
				"round %d: disk held open despite no active container (leaked handle):\n%v", round, err)
			continue
		}
		opened++

		got, out := lowresRound(l, round)
		check(fmt.Sprintf("round %d", round), got, out)
		for _, m := range lowresFailRE.FindAllStringSubmatch(out, -1) {
			l.failures.add(m[1], m[2])
		}
		flushed = got["WRITTEN"]

		holder := 0
		if round%4 == 3 { // close with a file open
			// an open that fails under low resources is allowed, as any other failure
			_ = wait.Tries(3, 0, func() (err error) {
				if holder, err = c.G.HoldOpen(l.letter+`:\held.txt`, 10*time.Minute); err != nil {
					l.failures.add("hold", err.Error())
				}
				return err
			})
		}
		l.forceClose(round)
		if holder != 0 {
			c.G.Kill(holder)
			forced++
		}
	}

	l.failures.log(c)
	c.Logf("low resources: %d/%d opens (%d forced with open file), %d verified writes, deliberate allocation failures: %d",
		opened, rounds, forced, verified, c.ExpectFaults())
	c.Expect(opened >= 3 && verified >= 1, "too few opens (%d) or verified writes (%d)", opened, verified)

	l.finish("lowres", func() {
		got, out := lowresRound(l, 1000)
		check("at the end", got, out)
		written := got["WRITTEN"] != ""
		// WinBtrfs, like Linux's btrfs, goes read-only when a commit fails (here: for want of memory, and a
		// commit allocates a lot) and stays so until it's mounted again: by design. Allowed when the log shows it so.
		if !written && c.FS.Name() == "btrfs" && lowresReadOnlyRE.MatchString(out) {
			c.Logf("at the end: WinBtrfs went read-only after a commit failed for want of memory (by design)")
			written = true
		}
		c.Expect(got["X"] != "" && (flushed == "" || got["W"] != "") && written, "at the end:\n%s", out)
	})
}
