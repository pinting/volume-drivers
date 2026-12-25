// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/common/wait"
	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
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
	rc, out := c.Run(fmt.Sprintf(`cmd /c '"%s" %s 2>&1' | Out-String`, path, strings.Join(args, " ")), 10*time.Minute)

	c.Logf("%s %s: exit code %d\n%s", c.Test.ID, path, rc, report.Tail(out, 1500))

	return rc, out
}

// installedWinluks runs the winluks.exe that the installer put into C:\opt\bin, with a passphrase if it isn't "".
func installedWinluks(c *harness.Ctx, pass, args string) (int, string) {
	stdin := ""

	if pass != "" {
		stdin = vm.Quote(pass) + " | "
	}

	return c.Run(stdin+`& C:\opt\bin\winluks.exe `+args+` 2>&1 | Out-String`, 5*time.Minute)
}

// lockUser is the standard user E19 and E20 try the installed folders as.
const lockUser = "e19user"

// makeLockUser creates lockUser (again) and returns its password; it is removed at the end.
func makeLockUser(c *harness.Ctx) string {
	pw := fmt.Sprintf("E19-%d-x!", c.Seed)

	c.MustRunPS(fmt.Sprintf(`Remove-LocalUser %[1]s -ErrorAction SilentlyContinue
New-LocalUser %[1]s -Password (ConvertTo-SecureString '%[2]s' -AsPlainText -Force) -AccountNeverExpires -PasswordNeverExpires | Out-Null`, lockUser, pw), time.Minute)

	c.Defer(func() { c.RunPS(`Remove-LocalUser `+lockUser+` -ErrorAction SilentlyContinue`, time.Minute) })

	return pw
}

// lockProbe tries, as lockUser (a standard user), to add, change, delete and rename what is in
// dir, and to rename dir's parent, then to read exe; it returns one line for each of these that
// went otherwise than for an administrators' folder (nothing: dir is as it should be).
func lockProbe(c *harness.Ctx, pw, dir, exe string) string {
	return strings.TrimSpace(c.MustRunPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Add-Type -Namespace E19 -Name Logon -MemberDefinition @'
[DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)] public static extern bool LogonUser(string user, string domain, string password, int type, int provider, out IntPtr token);
[DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] static extern Microsoft.Win32.SafeHandles.SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
// what renaming a folder needs: DELETE on it, or delete-child on its parent; open files in it don't matter here
public static void OpenToRename(string name) {
	using (var h = CreateFileW(name, 0x10000, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
		int e = Marshal.GetLastWin32Error();
		if (h.IsInvalid) { if (e == 5) throw new UnauthorizedAccessException(name); throw new System.ComponentModel.Win32Exception(e); }
	}
}
'@
# (a running program's file can't be written by anyone: that says nothing about its rights)
cmd /c 'taskkill /F /IM winlukstray.exe >nul 2>&1'
for ($i = 0; $i -lt 20 -and (Get-Process winlukstray -ErrorAction SilentlyContinue); $i++) { Start-Sleep -Milliseconds 500 }
$t = [IntPtr]::Zero
if (-not [E19.Logon]::LogonUser('%[1]s', '.', '%[2]s', 3, 0, [ref]$t)) { throw ('LogonUser: ' + [ComponentModel.Win32Exception]::new().Message) }
$id = [Security.Principal.WindowsIdentity]::new($t)
$d = '%[3]s'; $p = Split-Path $d; $exe = Join-Path $d '%[4]s'
$tries = @(
	@(('create a file in ' + $d), { [IO.File]::Create((Join-Path $d 'planted.dll')).Close() }),
	@(('write ' + $exe), { [IO.File]::Open($exe, 'Open', 'Write', 'ReadWrite, Delete').Close() }),
	@(('delete ' + $exe), { [IO.File]::Delete($exe) }),
	@(('rename ' + $d), { [E19.Logon]::OpenToRename($d) }),
	@(('rename ' + $p), { [E19.Logon]::OpenToRename($p) })
)
$out = [Collections.Generic.List[string]]::new()
[Security.Principal.WindowsIdentity]::RunImpersonated($id.AccessToken, [Action]{
	foreach ($x in $tries) {
		try { & $x[1]; $out.Add('ALLOWED: ' + $x[0]) } catch {
			$e = $_.Exception; while ($e.InnerException) { $e = $e.InnerException }
			if ($e -isnot [UnauthorizedAccessException]) { $out.Add('NOT DENIED BUT FAILED: ' + $x[0] + ': ' + $e.Message) }
		}
	}
	try { [IO.File]::ReadAllBytes($exe) | Out-Null } catch { $out.Add('DENIED: reading ' + $exe + ': ' + $_.Exception.Message) }
})
Remove-Item (Join-Path $d 'planted.dll') -Force -ErrorAction SilentlyContinue
$out`, lockUser, pw, dir, exe), 2*time.Minute))
}

// expectLocked checks that a standard user can't change what elevated programs run from dir.
func expectLocked(c *harness.Ctx, when, pw, dir, exe string) {
	out := lockProbe(c, pw, dir, exe)

	c.Expect(out == "", "%s: a standard user can change what elevated programs run from %s:\n%s", when, dir, out)
}

// installState is what the installers leave on the machine, one line per item.
func installState(c *harness.Ctx) string {
	return strings.ReplaceAll(strings.TrimSpace(c.MustRunPS(`
foreach ($s in 'winluks','winext4') { $v = Get-Service $s -ErrorAction SilentlyContinue; "service $s " + $(if ($v) { 'yes' } else { 'no' }) }
foreach ($f in 'winluks','winext4') { "driver $f " + $(if (Test-Path "$env:SystemRoot\System32\drivers\$f.sys") { (Get-FileHash "$env:SystemRoot\System32\drivers\$f.sys").Hash.ToLower() } else { 'no' }) }
foreach ($f in 'winluks.sys','winluks.exe','winlukstray.exe','uninstall-winluks.bat','winext4.sys','winext4.inf','uninstall-winext4.bat') { "file $f " + (Test-Path "C:\opt\bin\$f") }
'path ' + (([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';' | Where-Object { $_.TrimEnd('\') -ieq 'C:\opt\bin' }) | Measure-Object).Count
$t = Get-ScheduledTask WinLuksTray -ErrorAction SilentlyContinue; "task " + [bool]$t
if ($t -and ($t.Settings.DisallowStartIfOnBatteries -or $t.Settings.StopIfGoingOnBatteries -or $t.Settings.ExecutionTimeLimit -ne 'PT0S')) { 'the task ends on battery, or after some time' }
`, 2*time.Minute)), "\r", "")
}

// expectState waits a little for the machine's state (the Service Control Manager and the task
// scheduler take their time) to be what it has to be.
func expectState(c *harness.Ctx, when string, state func(*harness.Ctx) string, want string) {
	var got string
	ok := wait.Until(15*time.Second, time.Second, func() bool {
		got = state(c)

		return got == want
	})

	c.Expect(ok, "%s: the machine's state is\n%s\nexpected\n%s", when, got, want)
}

// installers is the state of E19: what is being installed, and as whom the installed folders are tried.
type installers struct {
	c        *harness.Ctx
	hashes   map[string]string // of the files in luks/dist and ext4/dist
	userPass string            // lockUser's
}

const installPass = "e19 installers"

// volumeOf waits a while for a volume with a file system to be there, and says whether one is.
func volumeOf(c *harness.Ctx, fileSystem string) bool {
	return wait.Until(20*time.Second, time.Second, func() bool {
		return strings.Contains(c.RunPS(`[IO.DriveInfo]::GetDrives() | Where-Object IsReady | ForEach-Object DriveFormat`, time.Minute).Stdout, fileSystem)
	})
}

func testInstallers(c *harness.Ctx) {
	t := installers{c: c, hashes: map[string]string{}}

	t.push()
	t.overRunningDrivers()
	t.remove()
	t.fresh()
	t.useContainer()
}

// push puts the folders a user would download into the guest.
func (t *installers) push() {
	c := t.c

	// WinBtrfs' files in C:\opt\bin would keep it in the PATH
	c.MustRunPS(`[void](New-Item -ItemType Directory -Force C:\e19); Get-Item C:\opt\bin\btrfs.exe,C:\opt\bin\uninstall-winbtrfs.bat -ErrorAction SilentlyContinue | Move-Item -Destination C:\e19 -Force; exit 0`, time.Minute)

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

			t.hashes[f] = strings.ToLower(h)
			paths = append(paths, p)
		}

		c.Must(c.Guest.Push(`C:\inst\`+d.name, paths...), "pushing %s", d.name)
	}
}

func (t *installers) expect(when string, installed bool) {
	svc, file, n := "no", "False", "0"
	sys := map[string]string{"winluks.sys": "no", "winext4.sys": "no"}

	if installed {
		svc, file, n, sys = "yes", "True", "1", t.hashes
	}

	lines := []string{"service winluks " + svc, "service winext4 " + svc,
		"driver winluks " + sys["winluks.sys"], "driver winext4 " + sys["winext4.sys"]}

	for _, f := range []string{"winluks.sys", "winluks.exe", "winlukstray.exe", "uninstall-winluks.bat", "winext4.sys", "winext4.inf", "uninstall-winext4.bat"} {
		lines = append(lines, "file "+f+" "+file)
	}

	expectState(t.c, "E19 "+when, installState, strings.Join(append(lines, "path "+n, "task "+file), "\n"))
}

func (t *installers) must(path string, args ...string) string {
	rc, out := batch(t.c, path, args...)

	t.c.Expect(rc == 0, "E19: %s failed with exit code %d:\n%s", path, rc, report.Tail(out, 1500))

	return out
}

func (t *installers) install() {
	t.must(`C:\inst\ext4\install.bat`, "--uid", "1234", "<nul")
	t.must(`C:\inst\luks\install.bat`, "<nul")
}

func (t *installers) settings(when string, uid, file, dir, removable int) {
	got := t.c.MustRunPS(`$p = Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\winext4\Parameters; '{0} {1} {2} {3} {4}' -f $p.DefaultUid, $p.DefaultGid, $p.DefaultFileMode, $p.DefaultDirMode, $p.AllowRemovable`, time.Minute)

	t.c.Expect(strings.TrimSpace(got) == fmt.Sprintf("%d %d %d %d %d", uid, uid, file, dir, removable),
		"E19 %s: the uid, gid and permissions of new files and folders, and AllowRemovable, are %q", when, got)
}

func (t *installers) testSigning() bool {
	return strings.Contains(t.c.MustRunPS(`(Get-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Control).SystemStartOptions`, time.Minute), "TESTSIGNING")
}

// overRunningDrivers installs over the drivers that are installed and running, another winext4.sys first: the one in
// System32 has to be replaced each time.
func (t *installers) overRunningDrivers() {
	c := t.c

	c.MustRunPS(`New-Item -ItemType Directory -Force C:\inst\other | Out-Null
Copy-Item C:\inst\ext4\* C:\inst\other
Add-Content C:\inst\other\winext4.sys 'another'`, 2*time.Minute)

	rc, out := batch(c, `C:\inst\other\install.bat`, "--uid", "12x")

	c.Expect(rc != 0 && strings.Contains(out, "not a Linux user id"), "E19: install.bat --uid 12x: exit code %d\n%s", rc, out)

	rc, out = batch(c, `C:\inst\other\install.bat`, "--uid", "1234", "--file-mode", "689")

	c.Expect(rc != 0 && strings.Contains(out, "not permissions"), "E19: install.bat --file-mode 689: exit code %d\n%s", rc, out)
	// (as an installation from before the settings for removable disks and permissions)
	c.MustRunPS(`$k = 'HKLM:\SYSTEM\CurrentControlSet\Services\winext4\Parameters'
foreach ($v in 'AllowRemovable','DefaultFileMode','DefaultDirMode') { Remove-ItemProperty $k $v -ErrorAction SilentlyContinue }`, time.Minute)

	t.must(`C:\inst\other\install.bat`, "--uid", "1234", "<nul")
	t.settings("over an older installation", 1234, 0o644, 0o755, 1)

	same := c.MustRunPS(`(Get-FileHash C:\inst\other\winext4.sys).Hash -eq (Get-FileHash "$env:SystemRoot\System32\drivers\winext4.sys").Hash`, 2*time.Minute)

	c.Expect(strings.TrimSpace(same) == "True", "E19: install.bat over a running driver didn't copy winext4.sys")
	t.install()
	t.expect("after installing over running drivers", true)

	t.userPass = makeLockUser(c)

	expectLocked(c, "E19 after installing over running drivers", t.userPass, `C:\opt\bin`, "winlukstray.exe")
	// a file somebody else put there (a DLL the tray would load first): refused
	c.MustRunPS(`New-Item -ItemType File -Force C:\opt\bin\version.dll | Out-Null
icacls C:\opt\bin\version.dll /setowner `+lockUser+` /Q | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'icacls /setowner failed' }`, time.Minute)

	rc, out = batch(c, `C:\inst\luks\install.bat`, "<nul")

	c.Expect(rc != 0 && strings.Contains(out, `C:\opt\bin\version.dll`), "E19: install.bat with a file of a standard user in C:\\opt\\bin: exit code %d\n%s", rc, out)
	c.MustRunPS(`Remove-Item -Force C:\opt\bin\version.dll`, time.Minute)
	t.must(`C:\inst\ext4\install.bat`, "--uid", "1234", "--file-mode", "0660", "--dir-mode", "070", "--no-removable")
	t.settings("after install.bat with all settings", 1234, 0o660, 0o070, 0)
	t.must(`C:\inst\ext4\install.bat`, "<nul")
	t.settings("after install.bat and Enter, over an installation with other settings", 1234, 0o660, 0o070, 0)
}

// remove runs both uninstallers and restarts, as the README says.
func (t *installers) remove() {
	c := t.c

	t.must(`C:\opt\bin\uninstall-winluks.bat`)
	t.must(`C:\opt\bin\uninstall-winext4.bat`)

	rc, out := batch(c, `C:\inst\ext4\install.bat`, "<nul")

	c.Expect(rc != 0 && strings.Contains(out, "Restart Windows"), "E19: install.bat between uninstall.bat and the restart: exit code %d\n%s", rc, out)
	c.Defer(func() { c.RunPS(`bcdedit /set testsigning on`, time.Minute) })
	c.MustRunPS(`bcdedit /set testsigning off | Out-Null`, time.Minute)
	c.Must(c.VM.Reboot(), "rebooting")
	t.expect("after uninstalling", false)
	c.Expect(!t.testSigning(), "E19: test signing is still on")
	// the folders' rights as earlier installers left them: inherited from C:\, which lets every user write
	c.MustRunPS(`icacls C:\opt /reset /Q | Out-Null; icacls C:\opt\bin /reset /T /Q | Out-Null`, 2*time.Minute)
	c.MustRunPS(`New-Item -ItemType File -Force C:\opt\bin\probe.txt | Out-Null`, time.Minute)

	out = lockProbe(c, t.userPass, `C:\opt\bin`, "probe.txt")
	lines := strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")

	c.Expect(slices.Contains(lines, `ALLOWED: create a file in C:\opt\bin`) && slices.Contains(lines, `ALLOWED: rename C:\opt`),
		"E19: with the old rights, the probe should have managed to plant a file and rename C:\\opt:\n%s", out)

	c.MustRunPS(`Remove-Item -Force C:\opt\bin\probe.txt`, time.Minute)
}

// fresh installs both, then restarts.
func (t *installers) fresh() {
	c := t.c

	t.must(`C:\inst\ext4\install.bat`, "<nul")
	t.settings("after install.bat and Enter", 1000, 0o644, 0o755, 0)
	t.must(`C:\inst\ext4\install.bat`, "--file-mode", "640", "--dir-mode", "750", "<nul")
	t.settings("after install.bat with other permissions", 1000, 0o640, 0o750, 0)

	out := t.must(`C:\inst\luks\install.bat`, "<nul")

	c.Expect(strings.Contains(out, "Restart Windows"), "E19: install.bat without test signing doesn't ask for a restart:\n%s", out)
	c.Must(c.VM.Reboot(), "rebooting")
	c.Expect(t.testSigning(), "E19: install.bat didn't turn on test signing")
	c.Expect(strings.Contains(c.RunPS(`C:\winluks\e4diag.exe stats`, time.Minute).Stdout, "self_test_failures=0"), "E19: the freshly installed WinExt4 doesn't run")
	t.expect("after a fresh installation", true)
	expectLocked(c, "E19 after a fresh installation", t.userPass, `C:\opt\bin`, "winext4.sys")
}

// useContainer uses an ext4 volume in a LUKS container, by the installed winluks.exe.
func (t *installers) useContainer() {
	const pw = installPass
	c := t.c
	plain := mkfsExt4(c, "e19", "", 128)

	c.Attach("e19r", plain.img, harness.DiskOpts{})
	c.Expect(!volumeOf(c, "ext4"), "E19: ext4 on a USB disk is mounted, though removable disks are to be left alone")
	c.Detach("e19r")

	ct := c.CreateContainerWith("e19", luks.Default(), plain.size, plain.img, pw)
	n := c.Attach("e19", ct.Path, harness.DiskOpts{NVMe: true})
	rc, opened := installedWinluks(c, pw, fmt.Sprintf("open disk%d", n))

	c.Expect(rc == 0, "E19: opening the container:\n%s", opened)

	status := c.ReadStatus()
	letter := ""

	for _, l := range strings.Fields(status) {
		if len(l) == 2 && l[1] == ':' && l[0] >= 'D' && l[0] <= 'Z' {
			letter = l[:1]
		}
	}

	c.Expect(letter != "", "E19: the container has no drive letter:\n%s\n%s", opened, status)
	c.MustRunPS(fmt.Sprintf(`$ErrorActionPreference='Stop'; [IO.File]::WriteAllText('%[1]s:\file.txt', 'written by the installed drivers')
New-Item -ItemType Directory '%[1]s:\dir' | Out-Null
if ([IO.DriveInfo]::new('%[1]s').DriveFormat -ne 'ext4') { throw 'not ext4: ' + [IO.DriveInfo]::new('%[1]s').DriveFormat }`, letter), 2*time.Minute)

	// uninstalling is refused while the container is open, and installing again doesn't disturb it
	rc, out := batch(c, `C:\inst\luks\uninstall.bat`)

	c.Expect(rc != 0 && strings.Contains(out, "still open"), "E19: uninstalling with an open container: exit code %d\n%s", rc, out)
	t.install()
	t.expect("after installing over an open container", true)
	t.usbContainer()

	got := c.MustRunPS(fmt.Sprintf(`[IO.File]::ReadAllText('%s:\file.txt')`, letter), 2*time.Minute)

	c.Expect(strings.TrimSpace(got) == "written by the installed drivers", "E19: the file in the open container reads %q", got)

	rc, out = installedWinluks(c, "", "close --all")

	c.Expect(rc == 0, "E19: closing the container:\n%s", out)
	c.Detach("e19")

	dec := c.Decrypt(ct)

	c.HostCheckFS(dec, "E19: the file system in the container")

	tree := hostManifest(c, dec, 512)

	for name, perm := range map[string]uint32{"file.txt": 0o640, "dir": 0o750} {
		e := tree[name]

		c.Expect(e != nil && e.UID == 1000 && e.GID == 1000 && e.Perm == perm, "E19: %s is %+v on the host, expected owner 1000:1000 and mode %o", name, e, perm)
	}
}

// usbContainer opens containers on USB disks, which goes as chosen at the (last) install or doesn't.
func (t *installers) usbContainer() {
	const pw = installPass
	c := t.c
	usb := c.CreateContainerWith("e19u", luks.Default(), 16<<20, "", pw)
	un := c.Attach("e19u", usb.Path, harness.DiskOpts{})

	for _, x := range []struct {
		arg  string
		want int
	}{{"<nul", 5}, {"--allow-removable", 0}, {"<nul", 0}, {"--no-removable", 5}, {"--allow-removable", 0}} {
		t.must(`C:\inst\luks\install.bat`, x.arg)

		rc, out := installedWinluks(c, pw, fmt.Sprintf("open disk%d --no-letter", un))

		c.Expect(rc == x.want, "E19: a container on a USB disk after install.bat %s: exit code %d, expected %d:\n%s", x.arg, rc, x.want, out)

		if rc == 0 && x.want == 0 {
			rc, out = installedWinluks(c, "", fmt.Sprintf("close disk%d", un))

			c.Expect(rc == 0, "E19: closing the container on the USB disk:\n%s", out)
		}
	}

	c.Detach("e19u")
}
