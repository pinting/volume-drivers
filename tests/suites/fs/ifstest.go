// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:      "F14",
		Name:    "ifstest",
		Run:     ifstest,
		Reboots: true,
		Title:   "Microsoft HLK IfsTest (every group, storage-logo settings), differential against plain disk; chkdsk and host checker consistent",
	})
}

const (
	ifsGuest    = `C:\ifstest`
	ifsArgs     = "/N 23456789AB /T /m /E -R /j /r C: -d %s /u ifstest /U *rw53w52"
	ifsStall    = 15 * time.Minute
	ifsRestarts = 3
)

var ifsDriverDevice = map[string]string{
	"ntfs":  `\Ntfs`,
	"exfat": `\exfat`,
	"ext4":  `\Device\WinExt4`,
	"btrfs": `\Btrfs`,
}

const ifsRunPS = `
$ErrorActionPreference = 'Continue'
Set-Location '{{dir}}'
Remove-Item -Force '{{dir}}\{{tag}}.*' -ErrorAction SilentlyContinue
$argsList = @('{{letter}}:') + ('{{args}}' -split ' ') + @('/n', '{{dir}}\{{tag}}.log') + ('{{excl}}' -split ' ' | Where-Object { $_ })
$p = Start-Process -FilePath '{{dir}}\ifstest.exe' -ArgumentList $argsList -WorkingDirectory '{{dir}}' -PassThru -WindowStyle Hidden ` + "`" + `
    -RedirectStandardOutput '{{dir}}\{{tag}}.out' -RedirectStandardError '{{dir}}\{{tag}}.err'
$null = $p.Handle

$deadline = (Get-Date).AddMilliseconds({{ms}})
$lastLen = -1
$since = Get-Date
while (-not $p.WaitForExit(30000)) {
    $len = (Get-Item '{{dir}}\{{tag}}.log' -ErrorAction SilentlyContinue).Length
    if ($len -ne $lastLen) {
        $lastLen = $len
        $since = Get-Date
    }
    if (((Get-Date) - $since).TotalMinutes -ge {{stallmin}}) {
        Stop-Process -Id $p.Id -Force
        $p.WaitForExit(60000) | Out-Null
        "IFSTEST STALLED"
        exit
    }
    if ((Get-Date) -gt $deadline) {
        Stop-Process -Id $p.Id -Force
        "IFSTEST TIMEOUT"
        exit
    }
}
"IFSTEST EXIT $($p.ExitCode)"
`

var (
	ifsTestRE   = regexp.MustCompile(`\+TEST\+(\w+)\s*:`)
	ifsStatusRE = regexp.MustCompile(`Status-Test: (\w+):(\w+)`)
	ifsFieldRE  = regexp.MustCompile(`^(\w[\w ]*?)\s*:(.*)$`)
)

func ifsLastStarted(text string) string {
	m := ifsStatusRE.FindAllStringSubmatch(text, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1] + ":" + m[len(m)-1][2]
}

// ifsParse parses IfsTest's ntlog output into the worst severity observed per Group:Test.
func ifsParse(text string) Outcomes {
	rank := map[string]int{"PASS": 0, "WARN": 1, "BLOCK": 2, "FAIL": 3}
	sevState := map[string]string{
		"SEV1": "FAIL", "SEV2": "FAIL", "SEV3": "FAIL",
		"ABORT": "FAIL", "BLOCK": "BLOCK", "WARN": "WARN",
	}
	res := Outcomes{}
	cur := ""
	var sev string
	var lines []string
	inEntry := false

	set := func(key, state, detail string) {
		res[key] = Outcome{OK: state == "PASS" || state == "WARN", State: state, Detail: detail}
	}
	finish := func() {
		if !inEntry {
			return
		}
		inEntry = false
		fields := map[string]string{}
		for _, l := range lines {
			if m := ifsFieldRE.FindStringSubmatch(l); m != nil {
				fields[strings.TrimSpace(m[1])] = strings.TrimSpace(m[2])
			}
		}
		key := cur
		if g, ok := fields["Group"]; ok {
			if t, ok := fields["Test"]; ok && g != t {
				key = g + ":" + t
			}
		}
		if key == "" {
			return
		}
		state := sevState[sev]
		old := res[key].State
		if old == "" {
			old = "PASS"
		}
		if state != "" && rank[state] > rank[old] {
			set(key, state, report.Head(strings.Join(strings.Fields(strings.Join(lines, " ")), " "), 400))
		}
	}

	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		if loc := ifsTestRE.FindStringSubmatchIndex(line); loc != nil {
			finish()
			kind := line[loc[2]:loc[3]]
			if t := ifsStatusRE.FindStringSubmatch(line); t != nil {
				cur = t[1] + ":" + t[2]
				if _, ok := res[cur]; !ok {
					set(cur, "PASS", "")
				}
			} else if _, ok := sevState[kind]; ok {
				inEntry, sev, lines = true, kind, []string{line[loc[1]:]}
			}
		} else if inEntry {
			if strings.HasPrefix(line, "WDKTUID") {
				finish()
			} else {
				lines = append(lines, line)
			}
		}
	}
	finish()
	return res
}

func ifstest(c *harness.Ctx) {
	kit := c.FetchSuite("fetch-ifstest.sh", "ifstest/kit/ntlog.dll")
	c.Must(c.G.PushTree(filepath.Dir(kit), ifsGuest), "pushing IfsTest kit")

	// Prepare test user, group, privileges, and case-sensitive kernel object names (requires reboot).
	c.MustPS(harness.RenderPS(`
Set-Location '{{dir}}'
secedit /export /cfg '{{dir}}\secedit.inf' | Out-Null
& .\ifscfg.exe
`, map[string]string{"dir": ifsGuest}), 5*time.Minute)

	c.Defer(func() {
		c.PS(harness.RenderPS(`
net user IFSTEST /delete
net localgroup IFSCHILD /delete
reg add 'HKLM\SYSTEM\CurrentControlSet\Control\FileSystem' /v NtfsQuotaNotifyRate /t REG_DWORD /d 0xe10 /f
reg add 'HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\kernel' /v obcaseinsensitive /t REG_DWORD /d 1 /f
secedit /configure /db '{{dir}}\secedit.sdb' /cfg '{{dir}}\secedit.inf' /overwrite /quiet
`, map[string]string{"dir": ifsGuest}), 10*time.Minute)
		c.Must(c.VM.Reboot(15*time.Minute), "rebooting after IfsTest cleanup")
	})
	c.Must(c.VM.Reboot(15*time.Minute), "rebooting for IfsTest setup")

	drv, ok := ifsDriverDevice[c.FS.Name()]
	if !ok {
		drv = `\` + c.FS.Windows()
	}
	dumps := c.Bugchecks()

	regressions := differential(c, "ifstest", 2*GiB, minPass(c, 150), func(v *harness.Volume) Outcomes {
		return runIfsTestOnVolume(c, v, drv)
	})
	c.ExpectNoNewBugchecks(dumps)
	c.Expect(len(regressions) == 0, "IfsTest tests passing on plain disk fail under %s (logs in %s):\n%s",
		c.Enc.Name(), c.Work, strings.Join(regressions[:min(40, len(regressions))], "\n"))
}

func runIfsTestOnVolume(c *harness.Ctx, v *harness.Volume, driverDev string) Outcomes {
	tag := strings.ToLower(c.Test.ID) + "_" + v.Enc.Name()
	t0 := time.Now()
	res := Outcomes{}
	var hung []string

	for attempt := 0; ; attempt++ {
		var excl []string
		for _, k := range hung {
			excl = append(excl, "-t", k[strings.Index(k, ":")+1:])
		}
		script := harness.RenderPS(ifsRunPS, map[string]string{
			"dir":      ifsGuest,
			"tag":      tag,
			"letter":   v.Letter,
			"args":     fmt.Sprintf(ifsArgs, driverDev),
			"excl":     strings.Join(excl, " "),
			"stallmin": fmt.Sprint(int(ifsStall.Minutes())),
			"ms":       fmt.Sprint(3 * 3600 * 1000),
		})
		r := c.PS(script, 3*time.Hour+10*time.Minute)
		text := c.Text(ifsGuest + `\` + tag + ".log")
		_ = os.WriteFile(c.Path(fmt.Sprintf("%s_ifstest%d.log", tag, attempt)), []byte(text), 0o644)
		res = ifsParse(text)

		if strings.Contains(r.Stdout, "IFSTEST STALLED") && attempt < ifsRestarts {
			last := ifsLastStarted(text)
			if last == "" {
				c.Expect(false, "ifstest on %s: stalled before starting any test", v.Letter)
				break
			}
			c.Logf("ifstest on %s:: %s stalled for %s; restarting without it", v.Letter, last, ifsStall)
			hung = append(hung, last)
			continue
		}
		c.Expect(strings.Contains(r.Stdout, "IFSTEST EXIT"), "ifstest on %s: did not finish: %s %s",
			v.Letter, r.Stdout, report.Head(r.Stderr, 500))
		break
	}

	for _, k := range hung {
		res[k] = Outcome{State: "HUNG", Detail: fmt.Sprintf("no progress for %s", ifsStall)}
	}
	counts := map[string]int{}
	for _, o := range res {
		counts[o.State]++
	}
	c.Logf("ifstest on %s (%s:): %d tests in %.0f s: PASS %d, WARN %d, BLOCK %d, FAIL %d, HUNG %d",
		v.Enc.Name(), v.Letter, len(res), time.Since(t0).Seconds(),
		counts["PASS"], counts["WARN"], counts["BLOCK"], counts["FAIL"], counts["HUNG"])
	return res
}
