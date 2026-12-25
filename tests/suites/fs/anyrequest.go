// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"strings"
	"time"

	"volume-drivers.test/internal/common/image"
	"volume-drivers.test/internal/common/report"
	"volume-drivers.test/internal/harness"
)

func init() {
	harness.Register(harness.Test{
		ID:   "F45",
		Name: "any-request",
		// (without them the disk is anyone's: exFAT lets any user dismount the volume under the others all the time)
		Needs:     acls,
		NeedsWhat: "permissions",
		Run:       anyRequest,
		Title: "a program of a standard user that sends random requests of every kind, with buffers that are too short, missing, " +
			"the kernel's, or taken away meanwhile: Windows goes on, every request ends, and nothing changes where the user may not write",
	})
}

// lockAndDismount tries to lock and to dismount a volume through every handle that a user gets, and to read its blocks,
// and prints the errors.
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

func anyRequest(c *harness.Ctx) {
	seconds := harness.EnvInt("F45_SECONDS", 150)
	user := c.StandardUser()
	v := c.NewVolume(harness.VolumeSpec{ID: "f45", Size: 512 * MiB, NVMe: fsxOnNVMe(c)})
	c.MustPS(harness.RenderPS(`
New-Item -ItemType Directory '{{l}}:\any', '{{l}}:\kept' | Out-Null
$r = New-Object Random 45
foreach ($n in 1..40) { $b = New-Object byte[] ($n * 7001); $r.NextBytes($b); [IO.File]::WriteAllBytes("{{l}}:\kept\$n.bin", $b) }
if ('{{acls}}' -eq 'true') {
    icacls '{{l}}:\any' /grant 'Users:(OI)(CI)F' | Out-Null
    icacls '{{l}}:\kept' /inheritance:r /grant 'Administrators:(OI)(CI)F' 'SYSTEM:(OI)(CI)F' 'Users:(OI)(CI)RX' | Out-Null
}
`, map[string]string{"l": v.Letter, "acls": fmt.Sprint(c.FS.Caps().ACLs)}), 5*time.Minute)
	want := c.GuestTree(v.Path("kept"))

	tried := strings.TrimSpace(user.Out(harness.RenderPS(lockAndDismount, map[string]string{"l": v.Letter}), 2*time.Minute))
	c.Expect(strings.Count(tried, "\n") == 17 && !strings.Contains(tried, "done") && !strings.Contains(tried, "read 4096"),
		"F45: a user may lock, dismount or read the volume:\n%s", tried)

	// (its output is watched, for a request that doesn't end has to be looked at while it is there)
	const log = `C:\Users\Public\anyreq.txt`
	pid, err := user.Spawn(fmt.Sprintf(`cmd /c %s %s %d %d \Device\WinLUKS \Device\WinExt4 \Btrfs > %s 2>&1`,
		c.Tool("anyreq.exe"), v.Path("any"), c.Seed, seconds, log))
	c.Must(err, "sending random requests")
	var out string
	for deadline := time.Now().Add(10 * time.Minute); ; {
		ended := c.G.WaitExit(pid, time.Second) == nil
		out = strings.TrimSpace(c.MustPS("Get-Content -Raw "+log, time.Minute))
		if ended {
			break
		}
		if strings.Contains(out, "STUCK") || time.Now().After(deadline) {
			c.G.Stuck()
			break
		}
	}
	c.Logf("F45: %s", out)
	c.Expect(strings.Contains(out, "ANYREQ_DONE"), "F45: %s", out)

	diffs := image.Compare(want, c.GuestTree(v.Path("kept")))
	c.Expect(len(diffs) == 0, "F45: files that the user may only read changed: %s", report.Head(strings.Join(diffs, "; "), 1500))

	// what the user made (in the root, too, by a rename to half a name) may have any owner, permissions and reparse
	// points by now; it can still be deleted
	left := c.PS(harness.RenderPS(`
foreach ($i in Get-ChildItem -Force '{{l}}:\' | Where-Object Name -notin 'kept', 'System Volume Information', '$RECYCLE.BIN') {
    takeown /f $i.FullName /r /d y 2>&1 | Out-Null
    takeown /f $i.FullName 2>&1 | Out-Null
    icacls $i.FullName /reset /t /c /l /q 2>&1 | Out-Null
    attrib -r -s -h $i.FullName /l 2>&1 | Out-Null
    attrib -r -s -h "$($i.FullName)\*" /s /d /l 2>&1 | Out-Null
    if ($i.Attributes -band 16) { cmd /c rmdir /s /q $i.FullName 2>&1 | Out-Null } else { cmd /c del /f /q /a $i.FullName 2>&1 | Out-Null }
}
Get-ChildItem -Force -Name '{{l}}:\' | Where-Object { $_ -notin 'kept', 'System Volume Information', '$RECYCLE.BIN' }`,
		map[string]string{"l": v.Letter}), 5*time.Minute).Stdout
	c.Expect(strings.TrimSpace(left) == "", "F45: the user's files can't be deleted: %s", left)
	settled(c, v)
}
