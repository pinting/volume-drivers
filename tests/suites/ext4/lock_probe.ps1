# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# E19 and E20: as a standard user, tries to add, change, delete and rename what's in a directory, to rename
# the directory's parent, and to read a program in it. Prints a line for each result that's different from
# what it should be for a directory belonging to administrators.
$ErrorActionPreference = 'Stop'

Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class Native {
    const int AccessDenied = 5;
    const int LogonNetwork = 3;
    const uint Delete = 0x10000;
    const int ShareAll = 7;
    const int OpenExisting = 3;
    const int BackupSemantics = 0x02000000;

    [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern bool LogonUser(string user, string domain, string password, int type, int provider, out IntPtr token);

    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr security, int disposition,
        int flags, IntPtr template);

    public static IntPtr LogOn(string user, string password) {
        IntPtr token;

        if (!LogonUser(user, ".", password, LogonNetwork, 0, out token))
            throw new Win32Exception(Marshal.GetLastWin32Error());

        return token;
    }

    // Renaming a directory needs either DELETE for it or delete-child for its parent. It doesn't matter here
    // whether files in it are open.
    public static void OpenToRename(string name) {
        using (SafeFileHandle file = CreateFileW(name, Delete, ShareAll, IntPtr.Zero, OpenExisting, BackupSemantics,
            IntPtr.Zero)) {
            int error = Marshal.GetLastWin32Error();

            if (file.IsInvalid && error == AccessDenied)
                throw new UnauthorizedAccessException(name);

            if (file.IsInvalid)
                throw new Win32Exception(error);
        }
    }
}
'@

$folder = '{{dir}}'
$parent = Split-Path $folder
$program = Join-Path $folder '{{exe}}'
$planted = Join-Path $folder 'planted.dll'
$lines = [Collections.Generic.List[string]]::new()

function Test-Denied($what, [scriptblock]$body) {
    try {
        & $body
        $lines.Add("ALLOWED: $what")
    } catch {
        $reason = $_.Exception.GetBaseException()

        if ($reason -isnot [UnauthorizedAccessException]) {
            $lines.Add("NOT DENIED BUT FAILED: ${what}: $($reason.Message)")
        }
    }
}

function Test-Folder {
    Test-Denied "create a file in $folder" { [IO.File]::Create($planted).Close() }
    Test-Denied "write $program" { [IO.File]::Open($program, 'Open', 'Write', 'ReadWrite, Delete').Close() }
    Test-Denied "delete $program" { [IO.File]::Delete($program) }
    Test-Denied "rename $folder" { [Native]::OpenToRename($folder) }
    Test-Denied "rename $parent" { [Native]::OpenToRename($parent) }

    try {
        [void][IO.File]::ReadAllBytes($program)
    } catch {
        $lines.Add("DENIED: reading ${program}: $($_.Exception.Message)")
    }
}

# nobody can write to the file of a running program, so this says nothing about its access rights
cmd.exe /c 'taskkill /F /IM winlukstray.exe >nul 2>&1'

for ($i = 0; $i -lt 20 -and (Get-Process winlukstray -ErrorAction SilentlyContinue); $i++) {
    Start-Sleep -Milliseconds 500
}

$user = [Security.Principal.WindowsIdentity]::new([Native]::LogOn('{{user}}', '{{password}}'))

[Security.Principal.WindowsIdentity]::RunImpersonated($user.AccessToken, [Action] { Test-Folder })
Remove-Item $planted -Force -ErrorAction SilentlyContinue
$lines
