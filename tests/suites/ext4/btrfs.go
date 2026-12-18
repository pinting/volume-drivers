// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/harness"
)

func init() {
	register(harness.Test{
		ID:      "E20",
		Name:    "btrfs-installer",
		Run:     testBtrfsInstaller,
		Reboots: true,
		Title:   "install.bat and uninstall.bat of WinBtrfs: it loads, formats and uses a volume, whose files belong to the Linux user it was told, and leaves nothing behind",
	})
}

// btrfsState is what the installer leaves on the machine, one line per item.
func btrfsState(c *harness.Ctx) string {
	return strings.ReplaceAll(strings.TrimSpace(c.MustPS(`
'service ' + [bool](Get-Service btrfs -ErrorAction SilentlyContinue)
foreach ($f in 'drivers\btrfs.sys','shellbtrfs.dll','ubtrfs.dll','mkbtrfs.exe') { "file $f " + (Test-Path "$env:SystemRoot\System32\$f") }
'folder ' + (Test-Path C:\opt\winbtrfs)
'package ' + [bool](Select-String -Quiet -SimpleMatch -Path "$env:SystemRoot\INF\oem*.inf" 'ROOT\btrfs')
foreach ($s in 'Root','TrustedPublisher') { "$s " + [bool](Get-ChildItem "Cert:\LocalMachine\$s" | Where-Object Subject -like 'CN=WinBtrfs on *') }
'key ' + [bool](Get-ChildItem Cert:\LocalMachine\My | Where-Object Subject -like 'CN=WinBtrfs on *')
'shell ' + (Test-Path 'Registry::HKEY_CLASSES_ROOT\CLSID\{2690B74F-F353-422D-BB12-401581EEF8F1}')
`, 2*time.Minute)), "\r", "")
}

func testBtrfsInstaller(c *harness.Ctx) {
	dumps := c.Bugchecks()
	expect := func(when string, installed bool) {
		yes := "False"
		if installed {
			yes = "True"
		}
		var want []string
		for _, l := range []string{"service", `file drivers\btrfs.sys`, "file shellbtrfs.dll", "file ubtrfs.dll", "file mkbtrfs.exe", "folder", "package", "Root", "TrustedPublisher", "shell"} {
			want = append(want, l+" "+yes)
			if l == "TrustedPublisher" {
				want = append(want, "key False")
			}
		}
		got := ""
		for i := 0; i < 10; i++ {
			if got = btrfsState(c); got == strings.Join(want, "\n") {
				return
			}
			time.Sleep(time.Second)
		}
		c.Fatalf("E20 %s: the machine's state is\n%s\nexpected\n%s", when, got, strings.Join(want, "\n"))
	}
	must := func(path string, args ...string) {
		rc, out := batch(c, path, args...)
		c.Expect(rc == 0, "E20: %s failed with exit code %d:\n%s", path, rc, out)
	}
	reboot := func() { c.Must(c.VM.Reboot(15*time.Minute), "rebooting") }
	installed := false
	c.Defer(func() {
		if installed {
			batch(c, `C:\inst\btrfs\uninstall.bat`)
			reboot()
		}
		c.PS(`Remove-Item -Recurse -Force C:\inst -ErrorAction SilentlyContinue`, time.Minute)
	})

	dist := filepath.Join(c.Root, "dist", "btrfs")
	files := func(dir string, names ...string) (paths []string) {
		for _, n := range names {
			paths = append(paths, filepath.Join(dir, n))
		}
		return
	}
	c.MustPS(`Add-MpPreference -ExclusionPath C:\inst,C:\opt -ErrorAction SilentlyContinue`, 2*time.Minute)
	c.Must(c.G.Push(`C:\inst\btrfs`, files(dist, "btrfs.inf", "btrfs-vol.inf", "install.bat", "uninstall.bat")...), "pushing WinBtrfs")
	c.Must(c.G.Push(`C:\inst\btrfs\amd64`, files(filepath.Join(dist, "amd64"), "btrfs.sys", "shellbtrfs.dll", "ubtrfs.dll", "mkbtrfs.exe")...), "pushing WinBtrfs")
	if strings.Contains(btrfsState(c), "service True") { // (from tests of Btrfs)
		must(`C:\opt\winbtrfs\uninstall.bat`)
		reboot()
	}
	expect("before installing", false)

	installed = true
	must(`C:\inst\btrfs\install.bat`, "<nul")
	expect("after installing", true)
	must(`C:\inst\btrfs\install.bat`, "--uid", "1234")
	expect("after installing again", true)
	expectLocked(c, "E20 after installing", makeLockUser(c), `C:\opt\winbtrfs`, `amd64\btrfs.sys`)
	reboot()
	c.Expect(strings.TrimSpace(c.MustPS(`(Get-Service btrfs).Status`, time.Minute)) == "Running", "E20: WinBtrfs doesn't run")

	img := c.Path("e20.img")
	c.Must(image.Sparse(img, 512<<20), "creating the disk")
	n := c.Attach("e20", img, harness.DiskOpts{NVMe: true})
	out := c.MustPS(fmt.Sprintf(`$ErrorActionPreference = 'Stop'
Initialize-Disk %[1]d -PartitionStyle GPT
$p = New-Partition -DiskNumber %[1]d -UseMaximumSize -AssignDriveLetter
$l = $p.DriveLetter
mkbtrfs.exe "${l}:" e20
if ($LASTEXITCODE) { throw "mkbtrfs: $LASTEXITCODE" }
for ($i = 0; $i -lt 30; $i++) { $d = [IO.DriveInfo]::GetDrives() | Where-Object { $_.IsReady -and $_.DriveFormat -eq 'Btrfs' }; if ($d) { break }; Start-Sleep 1 }
if (-not $d) { throw 'no Btrfs volume' }
$root = $d[0].Name
[IO.File]::WriteAllText("${root}file.txt", 'written by WinBtrfs')
New-Item -ItemType Directory "${root}dir" | Out-Null
Add-Type -Namespace E20 -Name Lx -MemberDefinition @'
[DllImport("ntdll.dll")] static extern int NtQueryInformationFile(Microsoft.Win32.SafeHandles.SafeFileHandle h, long[] iosb, uint[] info, int length, int c);
[DllImport("kernel32.dll", CharSet = CharSet.Unicode)] static extern Microsoft.Win32.SafeHandles.SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
public static string Owner(string name) {
	var info = new uint[24];
	using (var h = CreateFileW(name, 0x88, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
		int status = NtQueryInformationFile(h, new long[2], info, 96, 70); // FileStatLxInformation
		return status != 0 ? status.ToString("x") : String.Format("{0} {1} {2}", info[19], info[20], Convert.ToString(info[21] & 4095, 8));
	}
}
'@
"file " + [E20.Lx]::Owner("${root}file.txt")
"dir " + [E20.Lx]::Owner("${root}dir")
`, n), 5*time.Minute)
	got := strings.Split(strings.ReplaceAll(strings.TrimSpace(out), "\r", ""), "\n")
	c.Expect(len(got) > 1 && got[len(got)-2] == "file 1234 1234 644" && got[len(got)-1] == "dir 1234 1234 755",
		"E20: owner and mode of new files after install.bat --uid 1234:\n%s", out)

	c.MustPS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", n), time.Minute)
	c.Detach("e20")
	must(`C:\opt\winbtrfs\uninstall.bat`)
	reboot()
	expect("after uninstalling", false)
	installed = false
	c.ExpectNoNewBugchecks(dumps)
}
