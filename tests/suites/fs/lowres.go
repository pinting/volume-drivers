// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/pattern"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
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
	lowresFailedRE = regexp.MustCompile(`(?i)allocations failed deliberately\s*:\s*(\d+)`)
	shaRE          = func(k string) *regexp.Regexp { return regexp.MustCompile(k + `=([0-9a-f]{64})`) }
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

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func lowres(c *harness.Ctx) {
	time.Sleep(90 * time.Second) // wait for Verifier's 1-minute post-boot fault delay

	files := hostFiles(c, image.Files{"x.bin": pattern.Bytes(1, 1, 1<<20)})
	hashX := files.Tree()["x.bin"]
	ct := c.FSContainer("lowres", luks.Default(), 128*MiB, c.FS, files)
	c.ProtectHeader(ct)

	dev := fmt.Sprintf("disk%d", c.Attach("lowres", ct.Path, harness.DiskOpts{}))
	letter := c.Letter()
	opened, forced, verified := 0, 0, 0
	expectW := ""
	reasons := map[string]int{}

	for round := 0; round < 60; round++ {
		rc, out := c.Winluks(fmt.Sprintf("open %s --letter %s", dev, letter),
			vm.WinluksOpts{Passphrase: harness.Pass(pw), Timeout: 5 * time.Minute})
		if rc != 0 {
			why := head(lastLine(out), 160)
			reasons[why]++
			c.Expect(!strings.Contains(why, "in use") || !strings.Contains(c.Status(), "no containers are open"),
				"round %d: disk held open despite no active container (leaked handle):\n%s", round, out)
			continue
		}
		c.Expect(strings.Contains(out, "as "+letter+":"),
			"round %d: open succeeded without requested letter %s::\n%s", round, letter, out)
		opened++

		out = c.PS(harness.RenderPS(lowresRoundPS, map[string]string{
			"l": letter,
			"i": fmt.Sprint(round),
		}), 5*time.Minute).Stdout

		if m := shaRE("X").FindStringSubmatch(out); m != nil && hashX != "" {
			c.Expect(m[1] == hashX, "x.bin corrupted under low resources (round %d)\n%s", round, out)
		}
		if m := shaRE("W").FindStringSubmatch(out); m != nil && expectW != "" {
			c.Expect(m[1] == expectW, "flushed w.bin read back wrong (round %d)\n%s", round, out)
			verified++
		}
		c.Expect(expectW == "" || !regexp.MustCompile(`WFAIL: .*(Could not find|cannot find)`).MatchString(out),
			"flushed w.bin disappeared after reopen (round %d)\n%s", round, out)

		for _, key := range []string{"XFAIL", "WFAIL", "WRITEFAIL"} {
			for _, m := range regexp.MustCompile(key+`: (.*)`).FindAllStringSubmatch(out, -1) {
				reasons[key+": "+head(strings.TrimSpace(m[1]), 260)]++
			}
		}
		expectW = ""
		if m := shaRE("WRITTEN").FindStringSubmatch(out); m != nil {
			expectW = m[1]
		}

		holder := -1
		if round%4 == 3 {
			for try := 0; try < 3 && holder < 0; try++ {
				var err error
				holder, err = c.G.HoldOpen(letter+`:\held.txt`, 10*time.Minute)
				if err != nil {
					// an open that fails under low resources is allowed, as any other failure
					reasons["hold: "+head(err.Error(), 120)]++
					holder = -1
				}
			}
		}
		closed, closeOut := closeWithRetry(c, letter, reasons)
		c.Expect(closed, "round %d: container could not be closed in 30 attempts:\n%s", round, closeOut)
		if holder >= 0 {
			c.G.Kill(holder)
			forced++
		}
	}

	logFailureHistogram(c, reasons)

	query := c.PS("verifier /query | Out-String -Width 200", 2*time.Minute).Stdout
	failedAllocs := 0
	if m := lowresFailedRE.FindStringSubmatch(query); m != nil {
		fmt.Sscanf(m[1], "%d", &failedAllocs)
	}
	c.Logf("low resources: %d/60 opens (%d forced with open file), %d verified writes, deliberate allocation failures: %d",
		opened, forced, verified, failedAllocs)
	c.Expect(failedAllocs > 0, "low-resources simulation failed 0 allocations:\n%s", report.Tail(query, 2500))
	c.Expect(opened >= 3 && verified >= 1, "too few opens (%d) or verified writes (%d)", opened, verified)

	// at the end: what the failures left is mounted, closed clean and whole (allocations still
	// fail, so opening and closing may take a few tries)
	rc, out := 1, ""
	for try := 0; try < 20 && rc != 0; try++ {
		rc, out = c.Winluks(fmt.Sprintf("open %s --letter %s", dev, letter),
			vm.WinluksOpts{Passphrase: harness.Pass(pw), Timeout: 5 * time.Minute})
	}
	c.Expect(rc == 0, "opening the container at the end:\n%s", out)
	out = c.PS(harness.RenderPS(lowresRoundPS, map[string]string{"l": letter, "i": "1000"}), 5*time.Minute).Stdout
	m := shaRE("X").FindStringSubmatch(out)
	written := shaRE("WRITTEN").MatchString(out)
	// WinBtrfs, like Linux's btrfs, goes read-only when a commit fails (here: for want of memory, and a
	// commit allocates a lot) and stays so until it's mounted again: by design. Allowed when the log shows it so.
	if !written && c.FS.Name() == "btrfs" && lowresReadOnlyRE.MatchString(out) {
		c.Logf("at the end: WinBtrfs went read-only after a commit failed for want of memory (by design)")
		written = true
	}
	c.Expect(m != nil && m[1] == hashX && written, "at the end:\n%s", out)
	if expectW != "" {
		m = shaRE("W").FindStringSubmatch(out)
		c.Expect(m != nil && m[1] == expectW, "at the end: w.bin isn't what was flushed\n%s", out)
	}
	for try, rc2 := 0, 1; try < 20 && rc2 != 0; try++ {
		rc2, out = c.Winluks("close "+letter+":", vm.WinluksOpts{Timeout: 5 * time.Minute})
		rc = rc2
	}
	c.Expect(rc == 0, "closing the container at the end:\n%s", out)
	c.Detach("lowres")
	c.HostCheckFS(c.Decrypt(ct), "the file system after the failures")
}

func closeWithRetry(c *harness.Ctx, letter string, reasons map[string]int) (bool, string) {
	var out string
	for attempt := 0; attempt < 30; attempt++ {
		rc, text := c.Winluks("close "+letter+": --force", vm.WinluksOpts{Timeout: 5 * time.Minute})
		out = text
		if rc == 0 || strings.Contains(c.Status(), "no containers are open") {
			return true, out
		}
		reasons["close: "+head(lastLine(out), 150)]++
	}
	return false, out
}

func logFailureHistogram(c *harness.Ctx, reasons map[string]int) {
	type item struct {
		reason string
		count  int
	}
	list := make([]item, 0, len(reasons))
	for k, n := range reasons {
		list = append(list, item{k, n})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].count > list[j].count })
	for _, it := range list {
		c.Logf("low resources: %d x %s", it.count, it.reason)
	}
}
