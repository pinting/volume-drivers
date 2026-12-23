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
