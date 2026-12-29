// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	_ "embed"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:    "F15",
		Name:  "fstests",
		Run:   testFstests,
		Title: "third-party Win32/NT suites (winfsp-tests, winfstest, WinFsp fsx), differential against plain disk; chkdsk and host checker consistent",
	})
}

const fstGuest = `C:\fstests`

//go:embed winfsp_tests.ps1
var winfspTestsPS string

//go:embed winfstest.ps1
var winfstestPS string

// fsxRuns are the fsx runs from WinFsp. exfat contains different arguments for exFAT.
var fsxRuns = []struct {
	name  string
	args  string
	exfat string
}{
	{
		name:  "cached+uncached",
		args:  "-N 20000 -S 11 -C -F 4194304 -o 1048576",
		exfat: "-N 2000 -S 11 -C -F 4194304 -o 1048576",
	},
	{name: "reopen", args: "-N 10000 -S 12 -c 40"},
	{name: "ea", args: "-e -N 500 -S 13"},
	{name: "stream", args: "-f fsxstream -N 10000 -S 14"},
}

var (
	resultRE = regexp.MustCompile(`(?m)^RESULT (\S+) (OK|FAIL|TIMEOUT)(.*)$`)
	tapRE    = regexp.MustCompile(`(?m)^TAP (\S+) (\d+) (OK|FAIL)(.*)$`)
	fsxResRE = regexp.MustCompile(`(?m)^FSXRESULT (-?\d+)`)
)

func runSuiteScript(c *harness.Ctx, script string, v *harness.Volume) string {
	result := c.RunPS(harness.RenderPS(script, map[string]string{"dir": fstGuest, "letter": v.Letter}), 2*time.Hour)
	out := strings.ReplaceAll(result.Stdout, "\r", "")

	c.Expect(strings.Contains(out, "DONE"), "suite did not finish on %s::\n%s\n%s",
		v.Letter, report.Head(out, 2000), report.Head(result.Stderr, 1000))

	return out
}

func runWinfspTests(c *harness.Ctx, v *harness.Volume) Outcomes {
	outcomes := Outcomes{}

	for _, found := range resultRE.FindAllStringSubmatch(runSuiteScript(c, winfspTestsPS, v), -1) {
		outcomes[found[1]] = Outcome{OK: found[2] == "OK", State: found[2], Detail: strings.TrimSpace(found[3])}
	}

	return outcomes
}

func runWinfstest(c *harness.Ctx, v *harness.Volume) Outcomes {
	outcomes := Outcomes{}

	for _, found := range tapRE.FindAllStringSubmatch(runSuiteScript(c, winfstestPS, v), -1) {
		outcomes[found[1]+"#"+found[2]] = Outcome{OK: found[3] == "OK", State: found[3], Detail: strings.TrimSpace(found[4])}
	}

	return outcomes
}

// fsxScript runs one of the fsxRuns and prints the result.
const fsxScript = `
$work = '{{letter}}:\fsx'
New-Item -ItemType Directory -Force $work | Out-Null
Set-Location $work
Remove-Item -Force "$work\f_{{name}}*" -ErrorAction SilentlyContinue
$out = & '{{dir}}\fsx\fsx.exe' -q {{args}} f_{{name}} 2>&1 | Select-Object -Last 15
"FSXRESULT $LASTEXITCODE"
if ($LASTEXITCODE) { $out | ForEach-Object { "$_" } }
`

func runWinfspFsx(c *harness.Ctx, v *harness.Volume) Outcomes {
	outcomes := Outcomes{}

	for _, run := range fsxRuns {
		args := run.args

		if run.exfat != "" && c.FS.Name() == "exfat" {
			args = run.exfat
		}

		out := c.RunPS(harness.RenderPS(fsxScript, map[string]string{
			"dir":    fstGuest,
			"letter": v.Letter,
			"name":   run.name,
			"args":   args,
		}), time.Hour).Stdout

		found := fsxResRE.FindStringSubmatch(out)

		c.Expect(found != nil, "fsx (%s) did not finish on %s::\n%s", run.name, v.Letter, report.Head(out, 2000))

		if found[1] == "0" {
			outcomes[run.name] = Outcome{OK: true, State: "OK"}
		} else {
			outcomes[run.name] = Outcome{State: "FAIL", Detail: strings.TrimSpace(strings.ReplaceAll(out, "\r", ""))}
		}
	}

	return outcomes
}

func testFstests(c *harness.Ctx) {
	marker := c.FetchSuite("fetch-fstests.sh", "fstests/winfstest/winfstest.exe")
	root := filepath.Dir(filepath.Dir(marker))

	for _, sub := range []string{"winfsp", "winfstest", "python", "fsx"} {
		c.Must(c.Guest.PushTree(filepath.Join(root, sub), fstGuest+`\`+sub), "pushing %s", sub)
	}

	// Change the ._pth file of the embeddable Python so that it can import winfstest.
	c.MustRunPS(harness.RenderPS(`
$pth = Get-ChildItem '{{dir}}\python\python3*._pth' | Select-Object -First 1
if (-not (Select-String -LiteralPath $pth.FullName -SimpleMatch '{{dir}}\winfstest' -Quiet)) {
    Add-Content -LiteralPath $pth.FullName -Value '{{dir}}\winfstest'
}
`, map[string]string{"dir": fstGuest}), 0)

	suites := []struct {
		name string
		run  func(*harness.Ctx, *harness.Volume) Outcomes
	}{
		{name: "winfsp-tests", run: runWinfspTests},
		{name: "winfstest", run: runWinfstest},
		{name: "winfsp-fsx", run: runWinfspFsx},
	}

	var problems []string

	for _, s := range suites {
		problems = append(problems, runDifferential(c, s.name, GiB, func(v *harness.Volume) Outcomes {
			return s.run(c, v)
		})...)
	}

	c.Expect(len(problems) == 0, "third-party tests passing on plain disk fail under %s:\n%s",
		c.Enc.Name(), strings.Join(problems[:min(40, len(problems))], "\n"))
}
