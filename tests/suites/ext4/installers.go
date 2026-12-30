// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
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

const (
	luksInstall   = `C:\inst\luks\install.bat`
	ext4Install   = `C:\inst\ext4\install.bat`
	otherInstall  = `C:\inst\other\install.bat` // installs a different winext4.sys
	luksUninstall = `C:\opt\volume-drivers\winluks\uninstall.bat`
	ext4Uninstall = `C:\opt\volume-drivers\winext4\uninstall.bat`

	// what each installer makes and adds to the PATH
	luksPrograms = `C:\opt\volume-drivers\winluks\bin`
	ext4Programs = `C:\opt\volume-drivers\winext4\bin`
)

// machineStateScript prints everything that the installers leave behind, with one line per item.
const machineStateScript = `
foreach ($s in 'winluks','winext4') { $v = Get-Service $s -ErrorAction SilentlyContinue; "service $s " + $(if ($v) { 'yes' } else { 'no' }) }
foreach ($f in 'winluks','winext4') { "driver $f " + $(if (Test-Path "$env:SystemRoot\System32\drivers\$f.sys") { (Get-FileHash "$env:SystemRoot\System32\drivers\$f.sys").Hash.ToLower() } else { 'no' }) }
foreach ($d in 'winluks','winext4') {
    $dir = "C:\opt\volume-drivers\$d"
    "files of $d " + $(if (Test-Path $dir) { (Get-ChildItem -Recurse -File -Force $dir | ForEach-Object { $_.FullName.Substring($dir.Length + 1) } | Sort-Object) -join ' ' } else { 'no' })
    "path of $d " + @([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';' | Where-Object { $_.TrimEnd('\') -ieq "$dir\bin" }).Count
}
$t = Get-ScheduledTask WinLuksTray -ErrorAction SilentlyContinue; "task " + [bool]$t
if ($t -and ($t.Settings.DisallowStartIfOnBatteries -or $t.Settings.StopIfGoingOnBatteries -or $t.Settings.ExecutionTimeLimit -ne 'PT0S')) { 'the task ends on battery, or after some time' }
`

// installers is the state of E19.
type installers struct {
	c            *harness.Ctx
	hashes       map[string]string // hashes of the files in luks/dist and ext4/dist
	userPassword string            // password of lockUser
}

// ext4Settings contains the settings for WinExt4 made by the installer, i.e. the owner and
// permissions of new files, and whether removable disks get mounted.
type ext4Settings struct {
	user      int
	fileMode  int
	dirMode   int
	removable int
}

func testInstallers(c *harness.Ctx) {
	t := &installers{c: c, hashes: map[string]string{}}

	t.push()
	t.installOverRunning()
	t.checkForeignFile()
	t.checkSettings()
	t.remove()
	t.checkOldRights()
	t.installFresh()
	t.useContainer()
}

// push copies the directories that a user would download to the guest.
func (t *installers) push() {
	c := t.c

	for driver, files := range map[string][]string{
		"luks": {"winluks.sys", "winluks.exe", "winlukstray.exe", "install.bat", "uninstall.bat"},
		"ext4": {"winext4.sys", "winext4.inf", "mkext4.exe", "install.bat", "uninstall.bat"},
	} {
		var paths []string

		for _, name := range files {
			path := filepath.Join(c.Root, driver, "dist", name)
			paths = append(paths, path)
			t.hashes[name] = strings.ToLower(hashImage(c, path))
		}

		c.Must(c.Guest.Push(`C:\inst\`+driver, paths...), "pushing %s", driver)
	}
}

func (t *installers) checkMachine(when string, installed bool) {
	service, paths, task := "no", "0", "False"
	luksDriver, ext4Driver, luksFiles, ext4Files := "no", "no", "no", "no"

	if installed {
		service, paths, task = "yes", "1", "True"
		luksDriver, ext4Driver = t.hashes["winluks.sys"], t.hashes["winext4.sys"]
		luksFiles = `bin\winluks.exe bin\winlukstray.exe uninstall.bat winluks.sys`
		ext4Files = `bin\mkext4.exe uninstall.bat winext4.inf winext4.sys`
	}

	checkMachine(t.c, when, machineStateScript, []string{
		"service winluks " + service,
		"service winext4 " + service,
		"driver winluks " + luksDriver,
		"driver winext4 " + ext4Driver,
		"files of winluks " + luksFiles,
		"path of winluks " + paths,
		"files of winext4 " + ext4Files,
		"path of winext4 " + paths,
		"task " + task,
	})
}

func (t *installers) installBoth() {
	mustRunInstaller(t.c, ext4Install, "--uid", "1234", "<nul")
	mustRunInstaller(t.c, luksInstall, "<nul")
}

func (t *installers) checkExt4Settings(when string, want ext4Settings) {
	got := strings.TrimSpace(t.c.MustRunPS(`$p = Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\winext4\Parameters
'{0} {1} {2} {3} {4}' -f $p.DefaultUid, $p.DefaultGid, $p.DefaultFileMode, $p.DefaultDirMode, $p.AllowRemovable`, time.Minute))

	t.c.Expect(got == fmt.Sprintf("%d %d %d %d %d", want.user, want.user, want.fileMode, want.dirMode, want.removable),
		"E19 %s: the uid, gid and permissions of new files and folders, and AllowRemovable, are %q, expected %+v", when, got, want)
}

func (t *installers) hasTestSigning() bool {
	options := t.c.MustRunPS(`(Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Control).SystemStartOptions`, time.Minute)

	return strings.Contains(options, "TESTSIGNING")
}

// installOverRunning installs over drivers that are already installed and running, starting with a
// different winext4.sys. The one in System32 has to be replaced each time.
func (t *installers) installOverRunning() {
	c := t.c

	c.MustRunPS(`New-Item -ItemType Directory -Force C:\inst\other | Out-Null
Copy-Item C:\inst\ext4\* C:\inst\other
Add-Content C:\inst\other\winext4.sys 'another'`, 2*time.Minute)

	checkInstallerRefuses(c, "not a Linux user id", otherInstall, "--uid", "12x")
	checkInstallerRefuses(c, "not permissions", otherInstall, "--uid", "1234", "--file-mode", "689")

	// as after installing a version without the settings for removable disks and permissions
	c.MustRunPS(`$k = 'HKLM:\SYSTEM\CurrentControlSet\Services\winext4\Parameters'
foreach ($v in 'AllowRemovable','DefaultFileMode','DefaultDirMode') { Remove-ItemProperty $k $v -ErrorAction SilentlyContinue }`, time.Minute)

	mustRunInstaller(c, otherInstall, "--uid", "1234", "<nul")
	t.checkExt4Settings("over an older installation", ext4Settings{
		user:      1234,
		fileMode:  0o644,
		dirMode:   0o755,
		removable: 1,
	})

	same := c.MustRunPS(`$installed = (Get-FileHash "$env:SystemRoot\System32\drivers\winext4.sys").Hash
(Get-FileHash C:\inst\other\winext4.sys).Hash -eq $installed`, 2*time.Minute)

	c.Expect(strings.TrimSpace(same) == "True", "E19: install.bat over a running driver didn't copy winext4.sys")
	t.installBoth()
	t.checkMachine("after installing over running drivers", true)

	t.userPassword = createLockUser(c)

	checkLocked(c, "after installing over running drivers", t.userPassword, luksPrograms, "winlukstray.exe")
}

// checkForeignFile checks that the installer refuses if somebody else has put a file in the
// directory. This could be a DLL that the tray program would load.
func (t *installers) checkForeignFile() {
	const planted = luksPrograms + `\version.dll`

	t.c.MustRunPS(`New-Item -ItemType File -Force `+planted+` | Out-Null
icacls `+planted+` /setowner `+lockUser+` /Q | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'icacls /setowner failed' }`, time.Minute)

	checkInstallerRefuses(t.c, planted, luksInstall, "<nul")
	t.c.MustRunPS(`Remove-Item -Force `+planted, time.Minute)
}

// checkSettings checks that settings keep their values unless they're specified.
func (t *installers) checkSettings() {
	chosen := ext4Settings{
		user:      1234,
		fileMode:  0o660,
		dirMode:   0o070,
		removable: 0,
	}

	mustRunInstaller(t.c, ext4Install, "--uid", "1234", "--file-mode", "0660", "--dir-mode", "070", "--no-removable")
	t.checkExt4Settings("after install.bat with all settings", chosen)
	mustRunInstaller(t.c, ext4Install, "<nul")
	t.checkExt4Settings("after install.bat and Enter, over an installation with other settings", chosen)
}

// remove runs both uninstallers and restarts, as described in the README.
func (t *installers) remove() {
	c := t.c

	mustRunInstaller(c, luksUninstall)
	mustRunInstaller(c, ext4Uninstall)
	checkInstallerRefuses(c, "Restart Windows", ext4Install, "<nul")
	c.Defer(func() { c.RunPS(`bcdedit /set testsigning on`, time.Minute) })
	c.MustRunPS(`bcdedit /set testsigning off | Out-Null`, time.Minute)
	c.Must(c.VM.Reboot(), "rebooting")
	t.checkMachine("after uninstalling", false)
	c.Expect(!t.hasTestSigning(), "E19: test signing is still on")
}

// checkOldRights sets the access rights of the directories as older installers did, i.e. inherited
// from C:\, which allows all users to write. lock_probe.ps1 has to notice this, as otherwise it
// would be useless.
func (t *installers) checkOldRights() {
	c := t.c

	c.MustRunPS(`New-Item -ItemType Directory -Force `+luksPrograms+` | Out-Null
icacls C:\opt /reset /T /Q | Out-Null
New-Item -ItemType File -Force `+luksPrograms+`\probe.txt | Out-Null`, 2*time.Minute)

	out := probeFolder(c, t.userPassword, luksPrograms, "probe.txt")
	lines := strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")

	c.Expect(slices.Contains(lines, `ALLOWED: create a file in `+luksPrograms) && slices.Contains(lines, `ALLOWED: rename C:\opt`),
		"E19: with the old rights, the probe should have managed to plant a file and rename C:\\opt:\n%s", out)

	c.MustRunPS(`Remove-Item -Force `+luksPrograms+`\probe.txt`, time.Minute)
}

// installFresh installs both and restarts.
func (t *installers) installFresh() {
	c := t.c
	settings := ext4Settings{user: 1000, fileMode: 0o644, dirMode: 0o755}

	mustRunInstaller(c, ext4Install, "<nul")
	t.checkExt4Settings("after install.bat and Enter", settings)

	settings.fileMode, settings.dirMode = 0o640, 0o750

	mustRunInstaller(c, ext4Install, "--file-mode", "640", "--dir-mode", "750", "<nul")
	t.checkExt4Settings("after install.bat with other permissions", settings)

	out := mustRunInstaller(c, luksInstall, "<nul")

	c.Expect(strings.Contains(out, "Restart Windows"),
		"E19: install.bat without test signing doesn't ask for a restart:\n%s", out)

	c.Must(c.VM.Reboot(), "rebooting")
	c.Expect(t.hasTestSigning(), "E19: install.bat didn't turn on test signing")

	stats := c.RunPS(c.Tool("e4diag.exe")+" stats", time.Minute).Stdout

	c.Expect(strings.Contains(stats, "self_test_failures=0"),
		"E19: the freshly installed WinExt4 doesn't run:\n%s", stats)

	t.checkMachine("after a fresh installation", true)
	checkLocked(c, "after a fresh installation", t.userPassword, ext4Programs, "mkext4.exe")
}
