# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F21 and F24: checks all files on the volume, makes 30 random changes, and checks them again, while random
# allocations are failing. See lowresmeta.go for how files can be checked. Prints "BAD ..." for wrong
# contents, "OPFAIL: ..." for operations that have failed (which is allowed), and "CHECKED (WHEN): COUNT".
$ErrorActionPreference = 'Stop'

Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using Microsoft.Win32.SafeHandles;

public static class Content {
    const uint GenericRead = 0x80000000;
    const uint GenericWrite = 0x40000000;
    const uint ShareRead = 1;
    const uint OpenExisting = 3;
    const uint OpenAlways = 4;
    const int HashSize = 32;

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern SafeFileHandle CreateFileW(string name, uint access, uint share, IntPtr security, uint disposition,
        uint flags, IntPtr template);

    // FileStream in .NET Framework doesn't accept "file:stream" paths
    static FileStream Open(string path, uint access, uint share, uint disposition, FileAccess kind) {
        SafeFileHandle file = CreateFileW(path, access, share, IntPtr.Zero, disposition, 0, IntPtr.Zero);

        if (file.IsInvalid)
            throw new Win32Exception(Marshal.GetLastWin32Error());

        return new FileStream(file, kind);
    }

    public static FileStream OpenForWriting(string path) {
        return Open(path, GenericWrite, 0, OpenAlways, FileAccess.Write);
    }

    public static byte[] ReadAll(string path) {
        using (FileStream file = Open(path, GenericRead, ShareRead, OpenExisting, FileAccess.Read)) {
            byte[] bytes = new byte[file.Length];
            int done = 0;

            while (done < bytes.Length) {
                int count = file.Read(bytes, done, bytes.Length - done);

                if (count == 0)
                    break;

                done += count;
            }

            Array.Resize(ref bytes, done);

            return bytes;
        }
    }

    static byte PatternByte(long offset, int salt) {
        return (byte)(((offset * 131 + salt * 17) % 251) + 1);
    }

    public static byte[] MakePattern(int salt, long offset, int length) {
        byte[] bytes = new byte[length];

        for (int i = 0; i < length; i++)
            bytes[i] = PatternByte(offset + i, salt);

        return bytes;
    }

    // Returns the first offset for which the byte is neither 0 nor that of the pattern, or -1.
    public static long FindStrayByte(byte[] bytes, int salt) {
        for (long i = 0; i < bytes.LongLength; i++) {
            if (bytes[i] != 0 && bytes[i] != PatternByte(i, salt))
                return i;
        }

        return -1;
    }

    // Returns random bytes preceded by their hash.
    public static byte[] MakeHashed(Random random, int length) {
        byte[] body = new byte[length];
        byte[] bytes = new byte[HashSize + length];

        random.NextBytes(body);
        SHA256.Create().ComputeHash(body).CopyTo(bytes, 0);
        body.CopyTo(bytes, HashSize);

        return bytes;
    }

    public static bool IsHashed(byte[] bytes) {
        if (bytes.Length <= HashSize)
            return false;

        byte[] hash = SHA256.Create().ComputeHash(bytes, HashSize, bytes.Length - HashSize);

        for (int i = 0; i < HashSize; i++) {
            if (hash[i] != bytes[i])
                return false;
        }

        return true;
    }
}
'@

$root = '{{l}}:\m'
$sparse = {{sparse}}
$streams = {{streams}}
$random = New-Object Random {{seed}}
$streamSalt = 1000 # this doesn't depend on the name, as a stream stays the same after a rename or for a hard link
$isGone = 'ould not find|cannot find'

function Write-Failure($what, $failure) { "OPFAIL: ${what}: $($failure.Exception.Message -replace '\s+', ' ')" }

# Runs an operation that's allowed to fail, and doesn't report failures with a message that matches $expected.
function Invoke-Operation($what, [scriptblock]$body, $expected) {
    try { & $body } catch {
        if (-not $expected -or $_.Exception.Message -notmatch $expected) { Write-Failure $what $_ }
    }
}

# Tries to read a file several times. Reads are allowed to fail, but not to return wrong data.
function Read-File($path) {
    for ($attempt = 1; ; $attempt++) {
        try {
            return , [Content]::ReadAll($path)
        } catch {
            if ($attempt -ge 6 -or $_.Exception.Message -match $isGone) { throw }
        }
    }
}

function Test-Pattern($path, $salt, $when) {
    $bytes = Read-File $path
    $offset = [Content]::FindStrayByte($bytes, $salt)

    if ($offset -ge 0) { "BAD ($when): $path byte $offset of $($bytes.Length) isn't the pattern's or 0" }

    $script:checked++
}

function Test-Hashed($path, $when) {
    $bytes = Read-File $path

    if (-not [Content]::IsHashed($bytes)) { "BAD ($when): $path ($($bytes.Length) bytes) doesn't check out" }

    $script:checked++

    if ($streams) { Invoke-Operation "read stream ($when)" { Test-Pattern "${path}:s" $streamSalt $when } $isGone }
}

function Test-File($path, $when) {
    switch -Regex ([IO.Path]::GetFileName($path)) {
        '^[oh]\d+\.ok$' { Test-Hashed $path $when }
        '^t(\d+)\.bin$' { Test-Pattern $path ([int]$Matches[1]) $when }
    }
}

function Test-Volume($when) {
    $script:checked = 0

    try {
        $files = @([IO.Directory]::GetFiles($root, '*', 'AllDirectories'))
    } catch {
        Write-Failure "list ($when)" $_

        return
    }

    foreach ($path in $files) { Invoke-Operation "read ($when)" { Test-File $path $when } $isGone }

    "CHECKED ($when): $script:checked"
}

function Select-File($pattern) {
    try { $files = @([IO.Directory]::GetFiles($root, $pattern, 'AllDirectories')) } catch { return }

    if ($files.Count) { $files[$random.Next($files.Count)] }
}

function Select-Folder { "$root\d$($random.Next(4))" }

function New-Folder($path) { [void][IO.Directory]::CreateDirectory($path) }

function Use-File($path, $mode, [scriptblock]$body) {
    $file = New-Object IO.FileStream $path, $mode, 'Write', 'None'

    try { & $body $file } finally { $file.Dispose() }
}

# Creates a complete .ok, by writing a .tmp, flushing it, and renaming it. If there's an old one this replaces
# it.
function New-Hashed($number) {
    $folder = Select-Folder
    $new = "$folder\o$number.tmp"

    New-Folder $folder

    Use-File $new 'Create' {
        param($file)

        $bytes = [Content]::MakeHashed($random, 1 + $random.Next(131072))

        $file.Write($bytes, 0, $bytes.Length)
        $file.Flush($true)
    }

    $old = Select-File "o$number.ok"

    if ($old) { [IO.File]::Delete($old) }

    [IO.File]::Move($new, "$folder\o$number.ok")
}

function Move-Hashed {
    $path = Select-File '*.ok'
    $folder = Select-Folder

    if (-not $path) { return }

    $target = "$folder\$([IO.Path]::GetFileName($path))"

    New-Folder $folder

    if ($target -ne $path) { [IO.File]::Move($path, $target) }
}

function Rename-Hashed($number) {
    $path = Select-File 'o*.ok'

    if (-not $path -or (Select-File "o$number.ok")) { return }

    [IO.File]::Move($path, "$([IO.Path]::GetDirectoryName($path))\o$number.ok")
}

function Remove-One($pattern) {
    $path = Select-File $pattern

    if ($path) { [IO.File]::Delete($path) }
}

function Add-HardLink($number) {
    $path = Select-File 'o*.ok'
    $folder = Select-Folder

    if (-not $path -or (Select-File "h$number.ok")) { return }

    New-Folder $folder
    [void](New-Item -ItemType HardLink -Path "$folder\h$number.ok" -Value $path -ErrorAction Stop)
}

# Writes the pattern at a random offset. If this is beyond the end it leaves a hole.
function Write-Pattern($number) {
    $path = Select-File "t$number.bin"

    if (-not $path) { $path = "$(Select-Folder)\t$number.bin" }

    New-Folder ([IO.Path]::GetDirectoryName($path))

    $offset = $random.Next(524288)
    $length = 1 + $random.Next(98304)

    Use-File $path 'OpenOrCreate' {
        param($file)

        $file.Position = $offset
        $file.Write([Content]::MakePattern($number, $offset, $length), 0, $length)

        if ($random.Next(2)) { $file.Flush($true) }
    }
}

function Set-RandomSize {
    $path = Select-File 't*.bin'

    if (-not $path) { return }

    Use-File $path 'Open' {
        param($file)

        $file.SetLength($random.Next(655360))
    }
}

function Clear-Range {
    $path = Select-File 't*.bin'

    if (-not $path -or -not $sparse) { return }

    $ErrorActionPreference = 'Continue' # otherwise a line on stderr would cause an exception
    $output = fsutil.exe sparse setflag $path 2>&1

    if ($LASTEXITCODE) { throw "setflag: $output" }

    $output = fsutil.exe sparse setrange $path ($random.Next(8) * 65536) ((1 + $random.Next(4)) * 65536) 2>&1

    if ($LASTEXITCODE) { throw "setrange: $output" }
}

function Write-Stream {
    $path = Select-File '*.ok'

    if (-not $path -or -not $streams) { return }

    $offset = $random.Next(65536)
    $length = 1 + $random.Next(32768)
    $file = [Content]::OpenForWriting("${path}:s")

    try {
        $file.Position = $offset
        $file.Write([Content]::MakePattern($streamSalt, $offset, $length), 0, $length)

        if ($random.Next(3) -eq 0) { $file.SetLength($random.Next(98304)) }
    } finally {
        $file.Dispose()
    }
}

function Set-RandomAttributes {
    $path = Select-File '*'

    if ($path) { [IO.File]::SetAttributes($path, $(if ($random.Next(2)) { 'Hidden' } else { 'Normal' })) }
}

function Invoke-RandomChange {
    $number = $random.Next(12)

    switch ($random.Next(12)) {
        0 { Invoke-Operation 'new' { New-Hashed $number } }
        1 { Invoke-Operation 'move' { Move-Hashed } }
        2 { Invoke-Operation 'rename' { Rename-Hashed $number } }
        3 { Invoke-Operation 'delete' { Remove-One '*.ok' } }
        4 { Invoke-Operation 'hardlink' { Add-HardLink $number } }
        5 { Invoke-Operation 'write' { Write-Pattern $number } }
        6 { Invoke-Operation 'setlength' { Set-RandomSize } }
        7 { Invoke-Operation 'sparse' { Clear-Range } }
        8 { Invoke-Operation 'stream' { Write-Stream } }
        9 { Invoke-Operation 'rmdir' { [IO.Directory]::Delete((Select-Folder)) } 'not empty|ould not find' }
        10 { Invoke-Operation 'attributes' { Set-RandomAttributes } }
        11 { Invoke-Operation 'delete tmp' { Remove-One '*.tmp' } } # left behind by rounds that failed
    }
}

for ($i = 0; $i -lt 60 -and -not [IO.Directory]::Exists('{{l}}:\'); $i++) { Start-Sleep -Milliseconds 50 }

Invoke-Operation 'mkdir root' { New-Folder $root }
Test-Volume 'mounted'

for ($i = 0; $i -lt 30; $i++) { Invoke-RandomChange }

Test-Volume 'changed'
