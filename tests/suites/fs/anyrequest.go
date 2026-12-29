// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F45",
		Name: "any-request",
		// without ACLs any user can do anything to the disk, and on exFAT they would keep dismounting the
		// volume
		Needs:     hasACLs,
		NeedsWhat: "permissions",
		Run:       testAnyRequest,
		Title: "a program of a standard user that sends random requests of every kind, with buffers that are too short, missing, " +
			"the kernel's, or taken away meanwhile: Windows goes on, every request ends, and nothing changes where the user may not write",
	})
}

// lockAndDismount tries to lock and dismount a volume and to read its blocks using every type of
// handle that a user can get, and prints the errors.
const lockAndDismount = `
Add-Type -Namespace W -Name K -MemberDefinition '
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] public static extern Microsoft.Win32.SafeHandles.SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
[DllImport("kernel32.dll", SetLastError = true)] public static extern bool DeviceIoControl(Microsoft.Win32.SafeHandles.SafeFileHandle h, uint code, IntPtr i, int il, IntPtr o, int ol, out int n, IntPtr ov);
[DllImport("kernel32.dll", SetLastError = true)] public static extern bool ReadFile(Microsoft.Win32.SafeHandles.SafeFileHandle h, byte[] b, int l, out int n, IntPtr ov);'
Set-Content '{{l}}:\any\locked' 'x'
foreach ($name in '\\.\{{l}}:', '{{l}}:\any', '{{l}}:\any\locked') {
    foreach ($access in 0L, 0x20L, 0x80L, 0x02000000L, 0x80000000L, 0xc0000000L) {
        $line = '{0} {1:x}:' -f $name, $access
        foreach ($code in 0x90018, 0x9001c, 0x90020) { # lock, unlock, dismount
            $n = 0
            $h = [W.K]::CreateFileW($name, [uint32]$access, 7, 0, 3, 0x02000000, 0)
            if ($h.IsInvalid) { $line += ' open ' + [Runtime.InteropServices.Marshal]::GetLastWin32Error(); continue }
            $ok = [W.K]::DeviceIoControl($h, $code, 0, 0, 0, 0, [ref]$n, 0)
            $line += ' ' + $(if ($ok) { 'done' } else { [Runtime.InteropServices.Marshal]::GetLastWin32Error() })
            $h.Close()
        }
        if ($name -like '\\*') {
            $h = [W.K]::CreateFileW($name, [uint32]$access, 7, 0, 3, 0, 0)
            $b = New-Object byte[] 4096
            $line += $(if ($h.IsInvalid) { '' } elseif ([W.K]::ReadFile($h, $b, 4096, [ref]$n, 0)) { " read $n" } else { ' read ' + [Runtime.InteropServices.Marshal]::GetLastWin32Error() })
            $h.Close()
        }
        $line
    }
}`

// prepareFolders creates a directory where users are allowed to do anything, and one with files
// that they're only allowed to read.
const prepareFolders = `
New-Item -ItemType Directory '{{l}}:\any', '{{l}}:\kept' | Out-Null
$r = New-Object Random 45
foreach ($n in 1..40) { $b = New-Object byte[] ($n * 7001); $r.NextBytes($b); [IO.File]::WriteAllBytes("{{l}}:\kept\$n.bin", $b) }
icacls '{{l}}:\any' /grant 'Users:(OI)(CI)F' | Out-Null
icacls '{{l}}:\kept' /inheritance:r /grant 'Administrators:(OI)(CI)F' 'SYSTEM:(OI)(CI)F' 'Users:(OI)(CI)RX' | Out-Null
`

// deleteUsers deletes what the user has created, and prints what's left. This can also be in the
// root, because of renames to half of a name. By now these files can have any owner, permissions
// and reparse points, and on Btrfs also names that can only be opened by ID.
const deleteUsers = `
foreach ($i in Get-ChildItem -Force '{{l}}:\' | Where-Object Name -notin 'kept', 'System Volume Information', '$RECYCLE.BIN') {
    takeown /f $i.FullName /r /d y 2>&1 | Out-Null
    takeown /f $i.FullName 2>&1 | Out-Null
    $said = @(icacls $i.FullName /reset /t /c /l /q 2>&1 | Select-Object -Last 5)
    attrib -r -s -h $i.FullName /l 2>&1 | Out-Null
    attrib -r -s -h "$($i.FullName)\*" /s /d /l 2>&1 | Out-Null
    if ($i.Attributes -band 16) { $said += cmd /c rmdir /s /q $i.FullName 2>&1 | Select-Object -First 9 } else { cmd /c del /f /q /a $i.FullName 2>&1 | Out-Null }
    if ($i.Attributes -band 16 -and (Test-Path -LiteralPath $i.FullName)) {
        $lost = & '{{anyreq}}' remove $i.FullName
        if (Test-Path -LiteralPath $i.FullName) { $said; $lost }
    }
}
Get-ChildItem -Force -Name '{{l}}:\' | Where-Object { $_ -notin 'kept', 'System Volume Information', '$RECYCLE.BIN' }`

// lockVolume tries to lock the volume as an administrator, and prints the error, with 0 meaning
// that this worked.
const lockVolume = `
Add-Type -Namespace W -Name L -MemberDefinition '
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] public static extern Microsoft.Win32.SafeHandles.SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
[DllImport("kernel32.dll", SetLastError = true)] public static extern bool DeviceIoControl(Microsoft.Win32.SafeHandles.SafeFileHandle h, uint code, IntPtr i, int il, IntPtr o, int ol, out int n, IntPtr ov);'
foreach ($try in 1..20) {
    $n = 0; $e = 0
    $h = [W.L]::CreateFileW('\\.\{{l}}:', [uint32]0xc0000000L, 7, 0, 3, 0, 0)
    if ($h.IsInvalid -or -not [W.L]::DeviceIoControl($h, 0x90018, 0, 0, 0, 0, [ref]$n, 0)) { $e = [Runtime.InteropServices.Marshal]::GetLastWin32Error() }
    $h.Close()
    if ($e -eq 0) { break }
    Start-Sleep 1
}
$e`

func testAnyRequest(c *harness.Ctx) {
	user := c.CreateStandardUser()
	v := c.NewVolume(harness.VolumeSpec{ID: "f45", Size: 512 * MiB, NVMe: canUseNVMe(c)})
	letter := map[string]string{"l": v.Letter}

	c.MustRunPS(harness.RenderPS(prepareFolders, letter), 5*time.Minute)

	kept := c.HashGuestTree(v.Path("kept"))
	tried := strings.TrimSpace(user.ReadOutput(harness.RenderPS(lockAndDismount, letter), 2*time.Minute))

	c.Expect(strings.Count(tried, "\n") == 17 && !strings.Contains(tried, "done") && !strings.Contains(tried, "read 4096"),
		"F45: a user may lock, dismount or read the volume:\n%s", tried)

	// fsutil opens the volume with few access rights, and the privilege for managing volumes isn't
	// enabled in an elevated prompt
	code, dismounted := c.Run(fmt.Sprintf("fsutil volume dismount %s: 2>&1 | Out-String", v.Letter), 2*time.Minute)

	c.Expect(code == 0, "F45: an administrator can't dismount the volume: %s", dismounted)

	out := sendRequests(c, user, v.Path("any"))

	c.Logf("F45: %s", out)
	c.Expect(strings.Contains(out, "ANYREQ_DONE"), "F45: %s", out)
	checkTree(c, v.Path("kept"), kept, "F45: what the user may only read")

	if c.FS.Name() == "btrfs" { // the random requests occasionally create a name like this
		code, out := c.Run(fmt.Sprintf("%s colon %s", c.Tool("anyreq.exe"), v.Path("any")), time.Minute)

		c.Expect(code == 0, "F45: %s", out)

		// the driver can find what's still in memory without using the name
		code, out = c.Run(fmt.Sprintf("fsutil volume dismount %s: 2>&1 | Out-String", v.Letter), 2*time.Minute)
		c.Expect(code == 0, "F45: dismounting the volume with such a name on it: %s", out)
	}

	letter["anyreq"] = c.Tool("anyreq.exe")
	left := c.RunPS(harness.RenderPS(deleteUsers, letter), 5*time.Minute).Stdout

	c.Expect(strings.TrimSpace(left) == "", "F45: the user's files can't be deleted: %s", left)

	if c.FS.Name() == "ntfs" {
		c.Logf("F45: locking the volume afterwards: error %s", strings.TrimSpace(c.RunPS(harness.RenderPS(lockVolume, letter), 2*time.Minute).Stdout))
	}

	checkNoOrphans(c, v)
	checkSettled(c, v)
}

// sendRequests runs the program as the user and returns its output. We watch this while it's
// running, as a request that doesn't end has to be examined while it's still there.
func sendRequests(c *harness.Ctx, user *vm.Guest, folder string) string {
	const log = `C:\Users\Public\anyreq.txt`

	seconds := harness.GetEnvInt("F45_SECONDS", 150)
	pid, err := user.Spawn(fmt.Sprintf(`cmd /c %s %s %d %d \Device\WinLUKS \Device\WinExt4 \Btrfs > %s 2>&1`,
		c.Tool("anyreq.exe"), folder, c.Seed, seconds, log))

	c.Must(err, "sending random requests")

	deadline := time.Now().Add(time.Duration(seconds)*time.Second + 10*time.Minute)

	for {
		ended := c.Guest.WaitExit(pid, time.Second) == nil
		out := strings.TrimSpace(c.MustRunPS("Get-Content -Raw "+log, time.Minute))

		if ended {
			return out
		}

		if strings.Contains(out, "STUCK") || time.Now().After(deadline) {
			c.Guest.MarkStuck()

			return out
		}
	}
}
