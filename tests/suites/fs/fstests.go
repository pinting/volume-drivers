// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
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
		Run:   fstests,
		Title: "third-party Win32/NT suites (winfsp-tests, winfstest, WinFsp fsx), differential against plain disk; chkdsk and host checker consistent",
	})
}

const fstGuest = `C:\fstests`

const winfspTestsPS = `
$ErrorActionPreference = 'Continue'
$exe  = '{{dir}}\winfsp\winfsp-tests-x64.exe'
$work = '{{letter}}:\wfs'
New-Item -ItemType Directory -Force $work | Out-Null

foreach ($t in (& $exe --external --resilient --list)) {
    $t = $t.Trim()
    if (-not $t) { continue }
    Remove-Item -Recurse -Force "$work\*" -ErrorAction SilentlyContinue
    $p = Start-Process -FilePath $exe -ArgumentList '--external', '--resilient', $t ` + "`" + `
        -WorkingDirectory $work -NoNewWindow -PassThru ` + "`" + `
        -RedirectStandardOutput '{{dir}}\o.txt' -RedirectStandardError '{{dir}}\e.txt'
    if (-not $p.WaitForExit(180000)) {
        Stop-Process -Id $p.Id -Force
        "RESULT $t TIMEOUT"
        continue
    }
    $out = "$(Get-Content '{{dir}}\o.txt' -Raw)$(Get-Content '{{dir}}\e.txt' -Raw)"
    if ($out -match ([regex]::Escape($t) + '\.+ OK')) {
        "RESULT $t OK"
    } else {
        $flat = $out -replace '\s+', ' '
        "RESULT $t FAIL " + $flat.Substring(0, [Math]::Min(300, $flat.Length))
    }
}
"DONE"
`

const winfstestPS = `
$ErrorActionPreference = 'Continue'
$work = '{{letter}}:\wft'
New-Item -ItemType Directory -Force $work | Out-Null
Set-Location $work
$root = '{{dir}}\winfstest\t'

foreach ($f in Get-ChildItem $root -Recurse -Filter *.t | Sort-Object FullName) {
    $rel = $f.FullName.Substring($root.Length + 1).Replace('\', '/')
    $out = & '{{dir}}\python\python.exe' $f.FullName 2>&1
    foreach ($line in $out) {
        if ("$line" -match '^(not )?ok (\d+)(.*)$') {
            $state = if ($Matches[1]) { 'FAIL' } else { 'OK' }
            "TAP $rel $($Matches[2]) $state$($Matches[3])"
        }
    }
    "FILE $rel $LASTEXITCODE"
}
"DONE"
`

var fsxRuns = []struct{ name, args, exfat string }{
	{"cached+uncached", "-N 20000 -S 11 -C -F 4194304 -o 1048576", "-N 2000 -S 11 -C -F 4194304 -o 1048576"},
	{"reopen", "-N 10000 -S 12 -c 40", ""},
	{"ea", "-e -N 500 -S 13", ""},
	{"stream", "-f fsxstream -N 10000 -S 14", ""},
}

var (
	resultRE = regexp.MustCompile(`(?m)^RESULT (\S+) (OK|FAIL|TIMEOUT)(.*)$`)
	tapRE    = regexp.MustCompile(`(?m)^TAP (\S+) (\d+) (OK|FAIL)(.*)$`)
	fsxResRE = regexp.MustCompile(`(?m)^FSXRESULT (\S+) (-?\d+)`)
)

func runSuiteScript(c *harness.Ctx, tmpl, letter string) string {
	script := harness.RenderPS(tmpl, map[string]string{"dir": fstGuest, "letter": letter})
	r := c.PS(script, 2*time.Hour)
	out := strings.ReplaceAll(r.Stdout, "\r", "")
	c.Expect(strings.Contains(out, "DONE"), "suite did not finish on %s::\n%s\n%s",
		letter, report.Head(out, 2000), report.Head(r.Stderr, 1000))
	return out
}

func runWinfspTests(c *harness.Ctx, v *harness.Volume) Outcomes {
	res := Outcomes{}
	for _, m := range resultRE.FindAllStringSubmatch(runSuiteScript(c, winfspTestsPS, v.Letter), -1) {
		res[m[1]] = Outcome{OK: m[2] == "OK", State: m[2], Detail: strings.TrimSpace(m[3])}
	}
	return res
}

func runWinfstest(c *harness.Ctx, v *harness.Volume) Outcomes {
	res := Outcomes{}
	for _, m := range tapRE.FindAllStringSubmatch(runSuiteScript(c, winfstestPS, v.Letter), -1) {
		res[m[1]+"#"+m[2]] = Outcome{OK: m[3] == "OK", State: m[3], Detail: strings.TrimSpace(m[4])}
	}
	return res
}

func runWinfspFsx(c *harness.Ctx, v *harness.Volume) Outcomes {
	var b strings.Builder
	fmt.Fprintf(&b, "$ErrorActionPreference = 'Continue'\n$work = '%s'\nNew-Item -ItemType Directory -Force $work | Out-Null\nSet-Location $work\n",
		v.Path("fsx"))
	for _, r := range fsxRuns {
		args := r.args
		if r.exfat != "" && c.FS.Name() == "exfat" {
			args = r.exfat
		}
		fmt.Fprintf(&b, "Remove-Item -Force \"$work\\f_%[1]s*\" -ErrorAction SilentlyContinue\n"+
			"$o = & '%[3]s\\fsx\\fsx.exe' -q %[2]s f_%[1]s 2>&1 | Select-Object -Last 15\n"+
			"\"FSXRESULT %[1]s $LASTEXITCODE\"\n"+
			"if ($LASTEXITCODE) { $o | ForEach-Object { \"FSXOUT %[1]s $_\" } }\n", r.name, args, fstGuest)
	}
	b.WriteString("\"DONE\"\n")

	rr := c.PS(b.String(), 2*time.Hour)
	out := strings.ReplaceAll(rr.Stdout, "\r", "")
	c.Expect(strings.Contains(out, "DONE"), "fsx did not finish on %s::\n%s\n%s",
		v.Letter, report.Head(out, 2000), report.Head(rr.Stderr, 1000))

	res := Outcomes{}
	for _, m := range fsxResRE.FindAllStringSubmatch(out, -1) {
		var detail []string
		prefix := "FSXOUT " + m[1] + " "
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, prefix) {
				detail = append(detail, line[len(prefix):])
			}
		}
		ok := m[2] == "0"
		state := "FAIL"
		if ok {
			state = "OK"
		}
		res[m[1]] = Outcome{OK: ok, State: state, Detail: strings.Join(detail, "\n")}
	}
	return res
}

func fstests(c *harness.Ctx) {
	marker := c.FetchSuite("fetch-fstests.sh", "fstests/winfstest/winfstest.exe")
	root := filepath.Dir(filepath.Dir(marker))
	for _, sub := range []string{"winfsp", "winfstest", "python", "fsx"} {
		c.Must(c.G.PushTree(filepath.Join(root, sub), fstGuest+`\`+sub), "pushing %s", sub)
	}
	// Configure embeddable Python's ._pth file so it can import winfstest.
	c.MustPS(harness.RenderPS(`
$pth = Get-ChildItem '{{dir}}\python\python3*._pth' | Select-Object -First 1
if (-not (Select-String -LiteralPath $pth.FullName -SimpleMatch '{{dir}}\winfstest' -Quiet)) {
    Add-Content -LiteralPath $pth.FullName -Value '{{dir}}\winfstest'
}
`, map[string]string{"dir": fstGuest}), 0)

	suites := []struct {
		name string
		min  int
		run  func(*harness.Ctx, *harness.Volume) Outcomes
	}{
		{"winfsp-tests", 40, runWinfspTests},
		{"winfstest", 200, runWinfstest},
		{"winfsp-fsx", len(fsxRuns), runWinfspFsx},
	}
	var problems []string
	for _, s := range suites {
		problems = append(problems, differential(c, s.name, GiB, minPass(c, s.min), func(v *harness.Volume) Outcomes {
			return s.run(c, v)
		})...)
	}
	c.Expect(len(problems) == 0, "third-party tests passing on plain disk fail under %s:\n%s",
		c.Enc.Name(), strings.Join(problems[:min(40, len(problems))], "\n"))
}
