# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F42: prints a line for each way of renaming or linking something over an existing entry in $root, such as
# "posix folder over empty: STATUS replaced" (or kept).
$ErrorActionPreference = 'Stop'

Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;

public static class Native {
    const uint ReadAndDelete = 0x110000; // includes SYNCHRONIZE
    const int BackupSemantics = 0x02000000;
    const int OpenExisting = 3;
    const int FileRenameInformationEx = 65;
    const int FileLinkInformationEx = 72;

    [DllImport("ntdll.dll")]
    static extern uint NtSetInformationFile(IntPtr file, long[] status, byte[] info, int size, int kind);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    static extern IntPtr CreateFileW(string name, uint access, int share, IntPtr security, int disposition, int flags,
        IntPtr template);

    [DllImport("kernel32.dll")]
    public static extern bool CloseHandle(IntPtr handle);

    public static IntPtr Open(string name, uint access, int share) {
        IntPtr file = CreateFileW(name, access, share, IntPtr.Zero, OpenExisting, BackupSemantics, IntPtr.Zero);

        if (file == (IntPtr)(-1))
            throw new Win32Exception(Marshal.GetLastWin32Error(), name);

        return file;
    }

    // Returns the status of renaming or linking a file or directory to a name that already exists.
    public static string Replace(string from, string to, uint flags, bool link) {
        byte[] name = Encoding.Unicode.GetBytes("\\??\\" + to);
        byte[] info = new byte[24 + name.Length];

        BitConverter.GetBytes(flags).CopyTo(info, 0);
        BitConverter.GetBytes(name.Length).CopyTo(info, 16);
        name.CopyTo(info, 20);

        IntPtr file = Open(from, ReadAndDelete, 7);
        int kind = link ? FileLinkInformationEx : FileRenameInformationEx;
        uint status = NtSetInformationFile(file, new long[2], info, info.Length, kind);

        CloseHandle(file);

        return status.ToString("x");
    }
}
'@

function New-Entry($how, $path) {
    if ($how -ne 'folder') {
        [IO.File]::WriteAllText($path, 'new')

        return
    }

    New-Item -ItemType Directory $path | Out-Null
    [IO.File]::WriteAllText("$path\new", 'new')
}

function New-Victim($kind, $path) {
    if ($kind -eq 'file') {
        [IO.File]::WriteAllText($path, 'old')

        return
    }

    New-Item -ItemType Directory $path | Out-Null

    switch ($kind) {
        'full' { [IO.File]::WriteAllText("$path\old", 'old') }
        'readonly' { (Get-Item $path).Attributes = 'Directory, ReadOnly' }
        'stream' { try { [IO.File]::WriteAllText("\\?\${path}:s", 's') } catch { } } # this isn't possible on ext4
    }
}

function Open-Victim($kind, $path) {
    switch ($kind) {
        'open' { [Native]::Open($path, 0x80000000L, 3) }
        'openshared' { [Native]::Open($path, 0x80000000L, 7) }
        default { [IntPtr]::Zero }
    }
}

function Test-Content($path, $content) {
    (Test-Path $path -PathType Leaf) -and [IO.File]::ReadAllText($path) -eq $content
}

function Test-New($how, $path) {
    if ($how -ne 'folder') { return Test-Content $path 'new' }

    (Test-Path "$path\new") -and -not (Test-Path "${path}:s")
}

function Test-Old($kind, $path) {
    if ($kind -eq 'file') { return Test-Content $path 'old' }

    (Test-Path $path -PathType Container) -and -not (Test-Path "$path\new") -and
        (Test-Path "$path\old") -eq ($kind -eq 'full')
}

function Get-State($how, $kind, $from, $to) {
    $new = Test-New $how $to
    $old = Test-Old $kind $to
    $gone = -not (Test-Path $from)

    if ($new -and $gone -eq ($how -ne 'link')) { return 'replaced' }
    if ($old -and -not $gone) { return 'kept' }

    "in between (new $new, old $old, source gone $gone)"
}

function Test-Replacing($semantics, $how, $kind, $folder) {
    $from = "$folder\a"
    $to = "$folder\b"
    $flags = if ($semantics -eq 'posix') { 3 } else { 1 }

    New-Item -ItemType Directory $folder | Out-Null
    New-Entry $how $from
    New-Victim $kind $to

    $open = Open-Victim $kind $to
    $status = [Native]::Replace($from, $to, $flags, $how -eq 'link')

    if ($open -ne [IntPtr]::Zero) { [Native]::CloseHandle($open) | Out-Null }

    "$semantics $how over ${kind}: $status $(Get-State $how $kind $from $to)"
}

$number = 0

foreach ($semantics in 'plain', 'posix') {
    foreach ($how in 'file', 'link', 'folder') {
        foreach ($kind in 'file', 'empty', 'full', 'open', 'openshared', 'readonly', 'stream') {
            Test-Replacing $semantics $how $kind (Join-Path $root "f42-$number")
            $number++
        }
    }
}
