# F42: one line for each rename or link of an entry over another: "posix folder over empty: STATUS replaced|kept".
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @'
using System; using System.Runtime.InteropServices; using System.Text;
public static class F42 {
    [DllImport("ntdll.dll")] static extern uint NtSetInformationFile(IntPtr h, long[] iosb, byte[] info, int len, int cls);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)] static extern IntPtr CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
    [DllImport("kernel32.dll")] public static extern bool CloseHandle(IntPtr h);
    public static IntPtr Open(string name, uint access, int share) {
        IntPtr h = CreateFileW(name, access, share, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero);
        if (h == (IntPtr)(-1)) throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error(), name);
        return h;
    }
    public static string Replace(string from, string to, uint flags, bool link) {
        byte[] n = Encoding.Unicode.GetBytes("\\??\\" + to), b = new byte[24 + n.Length];
        BitConverter.GetBytes(flags).CopyTo(b, 0); BitConverter.GetBytes(n.Length).CopyTo(b, 16); n.CopyTo(b, 20);
        IntPtr h = Open(from, 0x110000, 7);
        uint status = NtSetInformationFile(h, new long[2], b, b.Length, link ? 72 : 65); // File(Link|Rename)InformationEx
        CloseHandle(h);
        return status.ToString("x");
    }
}
'@
$i = 0
foreach ($flags in 'plain', 'posix') { foreach ($how in 'file', 'link', 'folder') { foreach ($over in 'file', 'empty', 'full', 'open', 'openshared', 'readonly', 'stream') {
    $dir = Join-Path $root "f42-$i"; $i++
    New-Item -ItemType Directory $dir | Out-Null
    $a = "$dir\a"; $b = "$dir\b"
    if ($how -eq 'folder') { New-Item -ItemType Directory $a | Out-Null; [IO.File]::WriteAllText("$a\new", 'new') } else { [IO.File]::WriteAllText($a, 'new') }
    if ($over -eq 'file') { [IO.File]::WriteAllText($b, 'old') } else { New-Item -ItemType Directory $b | Out-Null }
    if ($over -eq 'full') { [IO.File]::WriteAllText("$b\old", 'old') }
    if ($over -eq 'readonly') { (Get-Item $b).Attributes = 'Directory, ReadOnly' }
    if ($over -eq 'stream') { try { [IO.File]::WriteAllText("\\?\${b}:s", 's') } catch { } } # (ext4 has none)
    $h = [IntPtr]::Zero
    if ($over -eq 'open') { $h = [F42]::Open($b, 0x80000000L, 3) } elseif ($over -eq 'openshared') { $h = [F42]::Open($b, 0x80000000L, 7) }
    $status = [F42]::Replace($a, $b, $(if ($flags -eq 'posix') { 3 } else { 1 }), $how -eq 'link')
    if ($h -ne [IntPtr]::Zero) { [F42]::CloseHandle($h) | Out-Null }
    $new = if ($how -eq 'folder') { (Test-Path "$b\new") -and -not (Test-Path "${b}:s") } else { (Test-Path $b -PathType Leaf) -and [IO.File]::ReadAllText($b) -eq 'new' }
    $old = if ($over -eq 'file') { (Test-Path $b -PathType Leaf) -and [IO.File]::ReadAllText($b) -eq 'old' } else { (Test-Path $b -PathType Container) -and -not (Test-Path "$b\new") -and (Test-Path "$b\old") -eq ($over -eq 'full') }
    $gone = -not (Test-Path $a)
    $state = if ($new -and $gone -eq ($how -ne 'link')) { 'replaced' } elseif ($old -and -not $gone) { 'kept' } else { "in between (new $new, old $old, source gone $gone)" }
    "$flags $how over ${over}: $status $state"
} } }
