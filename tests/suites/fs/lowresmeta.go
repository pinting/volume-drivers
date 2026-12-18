// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package fs

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"volume-drivers.test/internal/harness"
	"volume-drivers.test/internal/runtime/vm"
	"volume-drivers.test/internal/targets/luks"
)

func init() {
	harness.Register(harness.Test{
		ID:           "F21",
		Name:         "lowres-meta",
		Run:          lowresMeta,
		OnlyEnc:      "luks",
		OnlyEncWhy:   "tests WinLUKS under Driver Verifier low-resources simulation",
		LowResources: true,
		Title:        "low-resources simulation, metadata: renames, moves, deletes, hard links, streams, truncation, sparse ranges and directories while allocations fail at random; failures allowed, crashes/leaks/garbage/corruption forbidden",
	})
	harness.Register(harness.Test{
		ID:           "F24",
		Name:         "lowres-meta-plain",
		Run:          lowresMetaPlain,
		OnlyEnc:      "none",
		OnlyEncWhy:   "F21 does this inside WinLUKS; here the file system's driver is alone under the simulation",
		OwnDriver:    true,
		LowResources: true,
		Title:        "low-resources simulation, metadata, on a plain disk: F21's rounds with the file system's driver alone under the simulation, mounted and dismounted between rounds",
	})
}

// Every file the rounds make checks itself, whatever failed while it was made or changed:
//   - o<k>.ok (and its hard links h<k>.ok): written whole as a .tmp, flushed, then renamed: its
//     first 32 bytes are the SHA-256 of the rest. A .ok that doesn't check out was renamed
//     before its data was whole, or reads back another file's data.
//   - t<k>.bin and the .ok files' stream "s": written, truncated, extended and zeroed at random;
//     byte i is either the pattern's byte for i, never 0, or 0 (a hole, an extension, a zeroed
//     range). Anything else is stale data or another file's.
// Each round checks every file once the volume is mounted (what the last mount left), changes
// them, and checks them again.
const lowresMetaPS = `
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @"
using System;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using Microsoft.Win32.SafeHandles;
public static class LRM {
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern SafeFileHandle CreateFileW(string name, uint access, uint share, IntPtr sa, uint disposition, uint flags, IntPtr template);
    // (.NET Framework's FileStream refuses "file:stream" paths)
    public static FileStream Open(string path, bool write) {
        SafeFileHandle h = CreateFileW(path, write ? 0x40000000u : 0x80000000u, write ? 0u : 1u, IntPtr.Zero, write ? 4u : 3u, 0, IntPtr.Zero);
        if (h.IsInvalid) throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
        return new FileStream(h, write ? FileAccess.Write : FileAccess.Read);
    }
    public static byte[] ReadAll(string path) {
        using (FileStream fs = Open(path, false)) {
            byte[] b = new byte[fs.Length];
            int n = 0;
            while (n < b.Length) { int r = fs.Read(b, n, b.Length - n); if (r == 0) break; n += r; }
            if (n < b.Length) Array.Resize(ref b, n);
            return b;
        }
    }
    public static byte F(long i, int salt) { return (byte)(((i * 131 + salt * 17) % 251) + 1); }
    public static byte[] Pat(int salt, long off, int len) {
        byte[] b = new byte[len];
        for (int i = 0; i < len; i++) b[i] = F(off + i, salt);
        return b;
    }
    // -1 when every byte is its pattern byte or 0, else the first offset that isn't
    public static long CheckPat(byte[] b, int salt) {
        for (long i = 0; i < b.LongLength; i++) if (b[i] != 0 && b[i] != F(i, salt)) return i;
        return -1;
    }
    public static byte[] SelfValid(Random r, int len) {
        byte[] body = new byte[len];
        r.NextBytes(body);
        byte[] h = SHA256.Create().ComputeHash(body);
        byte[] all = new byte[32 + len];
        Array.Copy(h, all, 32);
        Array.Copy(body, 0, all, 32, len);
        return all;
    }
    public static bool IsSelfValid(byte[] b) {
        if (b.Length < 33) return false;
        byte[] h = SHA256.Create().ComputeHash(b, 32, b.Length - 32);
        for (int i = 0; i < 32; i++) if (h[i] != b[i]) return false;
        return true;
    }
}
"@
$root = '{{l}}:\m'
$sparse = {{sparse}}
$streams = {{streams}}
for ($k = 0; $k -lt 60 -and -not [IO.Directory]::Exists('{{l}}:\'); $k++) { Start-Sleep -Milliseconds 50 }

function Fail($what, $err) { "OPFAIL: ${what}: $($err.Exception.Message -replace '\s+', ' ')" }

# reads are tried a few times: a read that fails is allowed, one that returns wrong data isn't
function Read-All($path) {
    for ($k = 1; ; $k++) {
        try { return ,[LRM]::ReadAll($path) } catch {
            if ($k -ge 6 -or $_.Exception.Message -match 'ould not find|cannot find') { throw }
        }
    }
}

function Check-All($when) {
    $n = 0
    try { $files = @([IO.Directory]::GetFiles($root, '*', 'AllDirectories')) } catch { Fail "list ($when)" $_; return }
    foreach ($p in $files) {
        $name = [IO.Path]::GetFileName($p)
        try {
            if ($name -match '^[oh]\d+\.ok$') {
                $b = Read-All $p
                if (-not [LRM]::IsSelfValid($b)) { "BAD ($when): $p ($($b.Length) bytes) doesn't check out" }
                $n++
                if ($streams) {
                    $s = $null
                    try { $s = Read-All "${p}:s" } catch { if ($_.Exception.Message -notmatch 'ould not find|cannot find') { Fail "read stream ($when)" $_ } }
                    if ($null -ne $s) {
                        $off = [LRM]::CheckPat($s, 1000)
                        if ($off -ge 0) { "BAD ($when): ${p}:s byte $off of $($s.Length) isn't the pattern's or 0" }
                        $n++
                    }
                }
            } elseif ($name -match '^t(\d+)\.bin$') {
                $b = Read-All $p
                $off = [LRM]::CheckPat($b, [int]$Matches[1])
                if ($off -ge 0) { "BAD ($when): $p byte $off of $($b.Length) isn't the pattern's or 0" }
                $n++
            }
        } catch { if ($_.Exception.Message -notmatch 'ould not find|cannot find') { Fail "read ($when)" $_ } }
    }
    "CHECKED ($when): $n"
}

function Some-File($pattern) {
    try { $f = @([IO.Directory]::GetFiles($root, $pattern, 'AllDirectories')) } catch { return $null }
    if ($f.Count -eq 0) { return $null }
    $f[$rnd.Next($f.Count)]
}

function Some-Dir { "$root\d$($rnd.Next(4))" }

try { [void][IO.Directory]::CreateDirectory($root) } catch { Fail 'mkdir root' $_ }
Check-All 'mounted'

$rnd = New-Object Random {{seed}}
for ($op = 0; $op -lt 30; $op++) {
    $k = $rnd.Next(12)
    switch ($rnd.Next(11)) {
        0 { # a whole new .ok: .tmp, flushed, renamed (over the old one, if any)
            $d = Some-Dir
            try {
                [void][IO.Directory]::CreateDirectory($d)
                $tmp = "$d\o$k.tmp"
                $fs = New-Object IO.FileStream($tmp, 'Create', 'Write', 'None')
                try { $b = [LRM]::SelfValid($rnd, 1 + $rnd.Next(131072)); $fs.Write($b, 0, $b.Length); $fs.Flush($true) } finally { $fs.Dispose() }
                $old = Some-File "o$k.ok"
                if ($old) { [IO.File]::Delete($old) }
                [IO.File]::Move($tmp, "$d\o$k.ok")
            } catch { Fail 'new' $_ }
        }
        1 { # move a .ok to another directory
            $p = Some-File '*.ok'; $d = Some-Dir
            if ($p) { try { [void][IO.Directory]::CreateDirectory($d); $t = "$d\$([IO.Path]::GetFileName($p))"; if ($t -ne $p) { [IO.File]::Move($p, $t) } } catch { Fail 'move' $_ } }
        }
        2 { # rename a .ok to a free name
            $p = Some-File 'o*.ok'
            if ($p -and -not (Some-File "o$k.ok")) { try { [IO.File]::Move($p, "$([IO.Path]::GetDirectoryName($p))\o$k.ok") } catch { Fail 'rename' $_ } }
        }
        3 { # delete
            $p = Some-File '*.ok'
            if ($p) { try { [IO.File]::Delete($p) } catch { Fail 'delete' $_ } }
        }
        4 { # hard link
            $p = Some-File 'o*.ok'; $d = Some-Dir
            if ($p -and -not (Some-File "h$k.ok")) {
                try { [void][IO.Directory]::CreateDirectory($d); [void](New-Item -ItemType HardLink -Path "$d\h$k.ok" -Value $p -ErrorAction Stop) } catch { Fail 'hardlink' $_ }
            }
        }
        5 { # t-file: the pattern written at a random place (extends with a hole if past the end)
            $p = Some-File "t$k.bin"; if (-not $p) { $p = "$(Some-Dir)\t$k.bin" }
            try {
                [void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($p))
                $off = $rnd.Next(524288); $len = 1 + $rnd.Next(98304)
                $fs = New-Object IO.FileStream($p, 'OpenOrCreate', 'Write', 'None')
                try { $fs.Position = $off; $b = [LRM]::Pat($k, $off, $len); $fs.Write($b, 0, $len); if ($rnd.Next(2)) { $fs.Flush($true) } } finally { $fs.Dispose() }
            } catch { Fail 'write' $_ }
        }
        6 { # t-file: truncate or extend
            $p = Some-File 't*.bin'
            if ($p) {
                try { $fs = New-Object IO.FileStream($p, 'Open', 'Write', 'None'); try { $fs.SetLength($rnd.Next(655360)) } finally { $fs.Dispose() } } catch { Fail 'setlength' $_ }
            }
        }
        7 { # t-file: a zeroed range (FSCTL_SET_ZERO_DATA)
            $p = Some-File 't*.bin'
            if ($p -and $sparse) {
                $o = & fsutil sparse setflag $p 2>&1
                if ($LASTEXITCODE -ne 0) { "OPFAIL: sparse setflag: $o" } else {
                    $o = & fsutil sparse setrange $p ($rnd.Next(8) * 65536) ((1 + $rnd.Next(4)) * 65536) 2>&1
                    if ($LASTEXITCODE -ne 0) { "OPFAIL: sparse setrange: $o" }
                }
            }
        }
        8 { # a .ok's stream: the pattern at a random place
            $p = Some-File '*.ok'
            if ($p -and $streams) {
                try {
                    $salt = 1000 # (not from the name: renames and hard links change that, not the stream)
                    $off = $rnd.Next(65536); $len = 1 + $rnd.Next(32768)
                    $fs = [LRM]::Open("${p}:s", $true)
                    try { $fs.Position = $off; $b = [LRM]::Pat($salt, $off, $len); $fs.Write($b, 0, $len); if ($rnd.Next(3) -eq 0) { $fs.SetLength($rnd.Next(98304)) } } finally { $fs.Dispose() }
                } catch { Fail 'stream' $_ }
            }
        }
        9 { # an empty directory away, or attributes changed
            if ($rnd.Next(2)) { try { [IO.Directory]::Delete((Some-Dir)) } catch { if ($_.Exception.Message -notmatch 'not empty|ould not find') { Fail 'rmdir' $_ } } }
            else { $p = Some-File '*'; if ($p) { try { [IO.File]::SetAttributes($p, $(if ($rnd.Next(2)) { 'Hidden' } else { 'Normal' })) } catch { Fail 'attributes' $_ } } }
        }
        10 { # stray .tmps (from failed rounds) away
            $p = Some-File '*.tmp'
            if ($p) { try { [IO.File]::Delete($p) } catch { Fail 'delete tmp' $_ } }
        }
    }
}

Check-All 'changed'
`

var (
	lrmBadRE     = regexp.MustCompile(`(?m)^BAD .*$`)
	lrmOpFailRE  = regexp.MustCompile(`(?m)^OPFAIL: ([^:]*): (.*)$`)
	lrmCheckedRE = regexp.MustCompile(`CHECKED \((mounted|changed)\): (\d+)`)
)

func lowresMeta(c *harness.Ctx) {
	time.Sleep(90 * time.Second) // wait for Verifier's 1-minute post-boot fault delay

	ct := c.FSContainer("lowresmeta", luks.Default(), 160*MiB, c.FS, nil)
	c.ProtectHeader(ct)

	dev := fmt.Sprintf("disk%d", c.Attach("lowresmeta", ct.Path, harness.DiskOpts{}))
	letter := c.Letter()
	opened, rounds := 0, 0
	r := newLRMRounds(c, letter)
	ps, judge, reasons := r.ps, r.judge, r.reasons

	for round := 0; round < 40; round++ {
		rc, out := c.Winluks(fmt.Sprintf("open %s --letter %s", dev, letter),
			vm.WinluksOpts{Passphrase: harness.Pass(pw), Timeout: 5 * time.Minute})
		if rc != 0 {
			reasons["open: "+head(lastLine(out), 160)]++
			continue
		}
		opened++
		out = ps(round)
		if strings.Contains(out, "CHECKED (changed)") {
			rounds++
		}
		judge(round, out)

		closed, closeOut := closeWithRetry(c, letter, reasons)
		c.Expect(closed, "round %d: container could not be closed in 30 attempts:\n%s", round, closeOut)
	}

	logFailureHistogram(c, reasons)
	c.Logf("low resources, metadata: %d/40 opens, %d rounds done, %d file checks", opened, rounds, r.checked)
	c.Expect(opened >= 3 && rounds >= 3 && r.checked > 0, "too few opens (%d), finished rounds (%d) or checks (%d)", opened, rounds, r.checked)

	// at the end: what the failures left checks out once more, after a mount (allocations still fail)
	rc, out := 1, ""
	for try := 0; try < 20 && rc != 0; try++ {
		rc, out = c.Winluks(fmt.Sprintf("open %s --letter %s", dev, letter),
			vm.WinluksOpts{Passphrase: harness.Pass(pw), Timeout: 5 * time.Minute})
	}
	c.Expect(rc == 0, "opening the container at the end:\n%s", out)
	if rc == 0 {
		judge(1000, ps(1000))
		for try, rc2 := 0, 1; try < 20 && rc2 != 0; try++ {
			rc2, out = c.Winluks("close "+letter+":", vm.WinluksOpts{Timeout: 5 * time.Minute})
			rc = rc2
		}
		c.Expect(rc == 0, "closing the container at the end:\n%s", out)
	}
	c.Detach("lowresmeta")
	c.HostCheckFS(c.Decrypt(ct), "the file system after the failures")
}

// lrmRounds runs lowresMetaPS on a mounted volume and judges what it printed.
type lrmRounds struct {
	c       *harness.Ctx
	letter  string
	sparse  bool
	streams bool
	reasons map[string]int // failures allowed by the simulation, by what failed
	checked int            // file checks done
}

func newLRMRounds(c *harness.Ctx, letter string) *lrmRounds {
	caps := c.FS.Caps()
	return &lrmRounds{c: c, letter: letter, sparse: caps.Sparse, streams: caps.Streams, reasons: map[string]int{}}
}

func (r *lrmRounds) script(seed int) string {
	return harness.RenderPS(lowresMetaPS, map[string]string{
		"l":       r.letter,
		"seed":    fmt.Sprint(seed),
		"sparse":  map[bool]string{true: "$true", false: "$false"}[r.sparse],
		"streams": map[bool]string{true: "$true", false: "$false"}[r.streams],
	})
}

func (r *lrmRounds) ps(seed int) string {
	return r.c.PS(r.script(seed), 10*time.Minute).Stdout
}

func (r *lrmRounds) judge(round int, out string) {
	for _, bad := range lrmBadRE.FindAllString(out, -1) {
		r.c.Expect(false, "round %d: %s", round, bad)
	}
	for _, m := range lrmOpFailRE.FindAllStringSubmatch(out, -1) {
		r.reasons[m[1]+": "+head(strings.TrimSpace(m[2]), 200)]++
	}
	for _, m := range lrmCheckedRE.FindAllStringSubmatch(out, -1) {
		var n int
		fmt.Sscanf(m[2], "%d", &n)
		r.checked += n
	}
}

// lowresMetaPlain is F21 on a plain disk: the file system's driver is the only one Driver
// Verifier fails allocations for, and the harness mounts and dismounts the volume between rounds
// (taking the disk offline and online) where F21 opens and closes a container.
func lowresMetaPlain(c *harness.Ctx) {
	// the volume is made and mounted first: the simulation starts failing allocations a minute
	// after the boot that turned it on
	v := c.NewVolume(harness.VolumeSpec{ID: "lowresplain", Size: 160 * MiB})
	time.Sleep(90 * time.Second)

	r := newLRMRounds(c, v.Letter)
	mounted, opened, rounds := true, 0, 0
	// what Windows shows of the volume (after a failed mount or dismount)
	view := func() string {
		return c.PS(fmt.Sprintf(`
Add-Type -Namespace LRM -Name Dev -MemberDefinition '[DllImport("kernel32.dll", CharSet = CharSet.Unicode)] public static extern uint QueryDosDevice(string name, System.Text.StringBuilder target, int max);'
$sb = New-Object System.Text.StringBuilder 1024
"--- %[1]s: -> " + $(if ([LRM.Dev]::QueryDosDevice('%[1]s:', $sb, 1024)) { $sb.ToString() } else { "(none)" })
"--- Win32_Volume"; Get-CimInstance Win32_Volume | Format-Table -AutoSize DriveLetter,FileSystem,Label,DeviceID | Out-String -Width 200
"--- disk %[2]d"; Get-Disk -Number %[2]d | Format-List Number,OperationalStatus,IsOffline | Out-String
"--- partitions"; Get-Partition -DiskNumber %[2]d -ErrorAction SilentlyContinue | Format-Table -AutoSize PartitionNumber,DriveLetter,Size,AccessPaths | Out-String -Width 300
"--- fltmc"; fltmc volumes`, v.Letter, v.Disk), 2*time.Minute).Stdout
	}
	// a mount that failed leaves the disk online, maybe without a drive letter: the disk goes offline
	// by its number (a user's eject), so the next mount is the disk's arrival again
	offline := func() {
		c.PS(fmt.Sprintf("Set-Disk -Number %d -IsOffline $true", v.Disk), 5*time.Minute)
	}
	unmount := func(round int) bool {
		var err error
		for try := 0; try < 30; try++ {
			if err = v.TryUnmount(); err == nil {
				return true
			}
			if try == 0 {
				c.Logf("round %d: dismount failed (%v); the guest shows:\n%s", round, err, view())
			}
			r.reasons["unmount: "+head(lastLine(err.Error()), 160)]++
			time.Sleep(2 * time.Second)
		}
		logFailureHistogram(c, r.reasons)
		c.Expect(false, "round %d: the volume could not be dismounted in 30 attempts: %v", round, err)
		return false
	}

	for round := 0; round < 40; round++ {
		if !mounted {
			if err := v.TryMount(); err != nil {
				r.reasons["mount: "+head(lastLine(err.Error()), 160)]++
				c.Logf("round %d: mount failed (%s); the guest shows:\n%s", round, head(lastLine(err.Error()), 300), view())
				offline()
				continue
			}
			mounted = true
		}
		opened++
		c.Logf("round %d: mounted", round)
		out := r.ps(round)
		if strings.Contains(out, "CHECKED (changed)") {
			rounds++
		}
		r.judge(round, out)
		if !unmount(round) {
			return
		}
		mounted = false
	}

	logFailureHistogram(c, r.reasons)
	c.Logf("low resources, metadata, plain disk: %d/40 mounts, %d rounds done, %d file checks", opened, rounds, r.checked)
	c.Expect(opened >= 3 && rounds >= 3 && r.checked > 0, "too few mounts (%d), finished rounds (%d) or checks (%d)", opened, rounds, r.checked)

	// at the end: what the failures left checks out once more, after a mount (allocations still fail)
	var err error
	for try := 0; try < 20; try++ {
		if err = v.TryMount(); err == nil {
			break
		}
		offline()
	}
	c.Expect(err == nil, "mounting the volume at the end: %v", err)
	if err == nil {
		r.judge(1000, r.ps(1000))
		unmount(1000)
	}
	v.HostCheck()
}
