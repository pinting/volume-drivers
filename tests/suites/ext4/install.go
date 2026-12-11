// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	register(harness.Test{
		ID:      "E19",
		Name:    "installers",
		Run:     testInstallers,
		Reboots: true,
		Title:   "install.bat and uninstall.bat of both drivers, as the README says: over a running driver, removal, a fresh install without test signing, use of an ext4 volume in a LUKS container, with the container open",
	})
}

// batch runs a batch file from the pushed dist folders as administrator, as a user would.
func batch(c *harness.Ctx, path string, args ...string) (int, string) {
	r := c.PS(fmt.Sprintf(`$o = cmd /c '"%s" %s 2>&1' | Out-String
"RC=$LASTEXITCODE"
$o`, path, strings.Join(args, " ")), 10*time.Minute)
	rc := -1
	fmt.Sscanf(strings.TrimSpace(r.Stdout), "RC=%d", &rc)
	c.Logf("E19 %s: exit code %d\n%s", path, rc, report.Tail(strings.TrimSpace(r.Stdout+r.Stderr), 1500))
	return rc, r.Stdout + r.Stderr
}

// installState is what the installers leave on the machine, one line per item.
func installState(c *harness.Ctx) string {
	return strings.ReplaceAll(strings.TrimSpace(c.MustPS(`
foreach ($s in 'winluks','winext4') { $v = Get-Service $s -ErrorAction SilentlyContinue; "service $s " + $(if ($v) { 'yes' } else { 'no' }) }
foreach ($f in 'winluks','winext4') { "driver $f " + $(if (Test-Path "$env:SystemRoot\System32\drivers\$f.sys") { (Get-FileHash "$env:SystemRoot\System32\drivers\$f.sys").Hash.ToLower() } else { 'no' }) }
foreach ($f in 'winluks.sys','winluks.exe','winlukstray.exe','uninstall-winluks.bat','winext4.sys','winext4.inf','uninstall-winext4.bat') { "file $f " + (Test-Path "C:\opt\bin\$f") }
'path ' + (([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';' | Where-Object { $_.TrimEnd('\') -ieq 'C:\opt\bin' }) | Measure-Object).Count
schtasks /Query /TN WinLuksTray 2>&1 | Out-Null; "task " + ($LASTEXITCODE -eq 0)
`, 2*time.Minute)), "\r", "")
}

func testInstallers(c *harness.Ctx) {
	const pw = "e19 installers"
	dumps := c.Bugchecks()
	// a failure may leave a driver uninstalled: put back what the other tests need
	c.Defer(func() {
		c.PS(`taskkill /F /IM winlukstray.exe 2>&1 | Out-Null
schtasks /Delete /TN WinLuksTray /F 2>&1 | Out-Null
Remove-Item -Recurse -Force C:\inst -ErrorAction SilentlyContinue`, 2*time.Minute)
		if _, err := c.Env.Deploy(); err != nil {
			c.Logf("E19: deploying the drivers again: %v", err)
		}
	})
	c.MustPS(`Add-MpPreference -ExclusionPath C:\inst,C:\opt -ErrorAction SilentlyContinue`, 2*time.Minute)

	hashes := map[string]string{}
	for _, d := range []struct {
		name  string
		files []string
	}{
		{"luks", []string{"winluks.sys", "winluks.exe", "winlukstray.exe", "install.bat", "uninstall.bat"}},
		{"ext4", []string{"winext4.sys", "winext4.inf", "install.bat", "uninstall.bat"}},
	} {
		var paths []string
		for _, f := range d.files {
			p := filepath.Join(c.Root, d.name, "dist", f)
			h, err := image.FileSHA256(p)
			c.Must(err, "hashing %s", p)
			hashes[f] = strings.ToLower(h)
			paths = append(paths, p)
		}
		c.Must(c.G.Push(`C:\inst\`+d.name, paths...), "pushing %s", d.name)
	}
	state := func(installed bool) string {
		svc, file, n := "no", "False", "0"
		sys := map[string]string{"winluks.sys": "no", "winext4.sys": "no"}
		if installed {
			svc, file, n, sys = "yes", "True", "1", hashes
		}
		lines := []string{"service winluks " + svc, "service winext4 " + svc,
			"driver winluks " + sys["winluks.sys"], "driver winext4 " + sys["winext4.sys"]}
		for _, f := range []string{"winluks.sys", "winluks.exe", "winlukstray.exe", "uninstall-winluks.bat", "winext4.sys", "winext4.inf", "uninstall-winext4.bat"} {
			lines = append(lines, "file "+f+" "+file)
		}
		return strings.Join(append(lines, "path "+n, "task "+file), "\n")
	}
	expect := func(when string, installed bool) {
		got, want := "", state(installed)
		for i := 0; i < 10; i++ {
			if got = installState(c); got == want {
				return
			}
			time.Sleep(time.Second)
		}
		c.Fatalf("E19 %s: the machine's state is\n%s\nexpected\n%s", when, got, want)
	}
	must := func(path string, args ...string) string {
		rc, out := batch(c, path, args...)
		c.Expect(rc == 0, "E19: %s failed with exit code %d:\n%s", path, rc, report.Tail(out, 1500))
		return out
	}
	install := func() { must(`C:\inst\ext4\install.bat`, "--uid", "1234"); must(`C:\inst\luks\install.bat`) }
	owner := func(when string, want int) {
		got := c.MustPS(`$p = Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\winext4\Parameters; '{0} {1} {2}' -f $p.DefaultUid, $p.DefaultGid, $p.DefaultUmask`, time.Minute)
		c.Expect(strings.TrimSpace(got) == fmt.Sprintf("%d %d %d", want, want, 0o022), "E19 %s: new files' uid, gid and umask are %q", when, got)
	}
	testSigning := func() bool {
		return strings.Contains(c.MustPS(`(Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Control).SystemStartOptions`, time.Minute), "TESTSIGNING")
	}
	reboot := func() { c.Must(c.VM.Reboot(15*time.Minute), "rebooting") }

	// over the drivers that are installed and running, another winext4.sys first: the one in
	// System32 has to be replaced each time
	c.MustPS(`New-Item -ItemType Directory -Force C:\inst\other | Out-Null
Copy-Item C:\inst\ext4\* C:\inst\other
Add-Content C:\inst\other\winext4.sys 'another'`, 2*time.Minute)
	rc, out := batch(c, `C:\inst\other\install.bat`, "--uid", "12x")
	c.Expect(rc != 0 && strings.Contains(out, "not a Linux user id"), "E19: install.bat --uid 12x: exit code %d\n%s", rc, out)
	must(`C:\inst\other\install.bat`, "--uid", "1234")
	same := c.MustPS(`(Get-FileHash C:\inst\other\winext4.sys).Hash -eq (Get-FileHash "$env:SystemRoot\System32\drivers\winext4.sys").Hash`, 2*time.Minute)
	c.Expect(strings.TrimSpace(same) == "True", "E19: install.bat over a running driver didn't copy winext4.sys")
	install()
	expect("after installing over running drivers", true)
	owner("after install.bat --uid 1234", 1234)
	must(`C:\inst\ext4\install.bat`, "<nul")
	owner("after install.bat and Enter, over an installation with 1234", 1234)

	// removal, as the README says: both uninstallers, then a restart
	must(`C:\opt\bin\uninstall-winluks.bat`)
	must(`C:\opt\bin\uninstall-winext4.bat`)
	c.Defer(func() { c.PS(`bcdedit /set testsigning on`, time.Minute) })
	c.MustPS(`bcdedit /set testsigning off | Out-Null`, time.Minute)
	reboot()
	expect("after uninstalling", false)
	c.Expect(!testSigning(), "E19: test signing is still on")

	// a fresh installation: both, then a restart
	must(`C:\inst\ext4\install.bat`, "<nul")
	out = must(`C:\inst\luks\install.bat`)
	c.Expect(strings.Contains(out, "Restart Windows"), "E19: install.bat without test signing doesn't ask for a restart:\n%s", out)
	reboot()
	c.Expect(testSigning(), "E19: install.bat didn't turn on test signing")
	owner("after install.bat and Enter", 1000)
	c.Expect(strings.Contains(c.PS(`C:\winluks\e4diag.exe stats`, time.Minute).Stdout, "self_test_failures=0"), "E19: the freshly installed WinExt4 doesn't run")
	expect("after a fresh installation", true)

	// an ext4 volume in a LUKS container, by the installed winluks.exe
	plain := mkfsExt4(c, "e19", "", 128)
	ct := c.ContainerWith("e19", luks.Default(), plain.size, plain.img, pw)
	n := c.Attach("e19", ct.Path, harness.DiskOpts{NVMe: true})
	opened := c.PS(fmt.Sprintf(`$o = '%s' | & C:\opt\bin\winluks.exe open disk%d 2>&1 | Out-String; "RC=$LASTEXITCODE"; $o`, pw, n), 5*time.Minute).Stdout
	c.Expect(strings.Contains(opened, "RC=0"), "E19: opening the container:\n%s", opened)
	status := c.Status()
	letter := ""
	for _, l := range strings.Fields(status) {
		if len(l) == 2 && l[1] == ':' && l[0] >= 'D' && l[0] <= 'Z' {
			letter = l[:1]
		}
	}
	c.Expect(letter != "", "E19: the container has no drive letter:\n%s\n%s", opened, status)
	c.MustPS(fmt.Sprintf(`$ErrorActionPreference='Stop'; [IO.File]::WriteAllText('%[1]s:\file.txt', 'written by the installed drivers')
New-Item -ItemType Directory '%[1]s:\dir' | Out-Null
if ([IO.DriveInfo]::new('%[1]s').DriveFormat -ne 'ext4') { throw 'not ext4: ' + [IO.DriveInfo]::new('%[1]s').DriveFormat }`, letter), 2*time.Minute)

	// uninstalling is refused while the container is open, and installing again doesn't disturb it
	rc, out = batch(c, `C:\inst\luks\uninstall.bat`)
	c.Expect(rc != 0 && strings.Contains(out, "still open"), "E19: uninstalling with an open container: exit code %d\n%s", rc, out)
	install()
	expect("after installing over an open container", true)
	// containers on USB disks: as chosen at the (last) install
	usb := c.ContainerWith("e19u", luks.Default(), 16<<20, "", pw)
	un := c.Attach("e19u", usb.Path, harness.DiskOpts{})
	for _, allow := range []bool{false, true} {
		var args []string
		want := "RC=5"
		if allow {
			args, want = []string{"--allow-removable"}, "RC=0"
		}
		must(`C:\inst\luks\install.bat`, args...)
		out := c.PS(fmt.Sprintf(`$o = '%s' | & C:\opt\bin\winluks.exe open disk%d --no-letter 2>&1 | Out-String; "RC=$LASTEXITCODE"; $o`, pw, un), 5*time.Minute).Stdout
		c.Expect(strings.Contains(out, want), "E19: a container on a USB disk after install.bat %v:\n%s", args, out)
	}
	got := c.MustPS(fmt.Sprintf(`[IO.File]::ReadAllText('%s:\file.txt')`, letter), 2*time.Minute)
	c.Expect(strings.TrimSpace(got) == "written by the installed drivers", "E19: the file in the open container reads %q", got)

	closed := c.PS(`$o = & C:\opt\bin\winluks.exe close --all 2>&1 | Out-String; "RC=$LASTEXITCODE"; $o`, 5*time.Minute).Stdout
	c.Expect(strings.Contains(closed, "RC=0"), "E19: closing the container:\n%s", closed)
	c.Detach("e19")
	c.Detach("e19u")
	dec := c.Decrypt(ct)
	c.HostCheckFS(dec, "E19: the file system in the container")
	tree := hostManifest(c, dec, 512)
	for name, perm := range map[string]uint32{"file.txt": 0o644, "dir": 0o755} {
		e := tree[name]
		c.Expect(e != nil && e.UID == 1000 && e.GID == 1000 && e.Perm == perm, "E19: %s is %+v on the host, expected owner 1000:1000 and mode %o", name, e, perm)
	}
	c.ExpectNoNewBugchecks(dumps)
}
