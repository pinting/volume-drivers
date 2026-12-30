# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# E20: creates a volume on a new disk using mkbtrfs.exe, and prints the owner and mode of a new file and a new
# directory.
$ErrorActionPreference = 'Stop'

Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class Linux {
    const uint ReadAttributesAndEAs = 0x88;
    const int ShareAll = 7;
    const int OpenExisting = 3;
    const int BackupSemantics = 0x02000000;
    const int FileStatLxInformation = 70;
    const int StatLxSize = 96;

    [DllImport("ntdll.dll")]
    static extern int NtQueryInformationFile(SafeFileHandle file, long[] status, uint[] info, int size, int kind);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode)]
    static extern SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr security, int disposition,
        int flags, IntPtr template);

    // Returns "UID GID MODE" of a file or directory, or the status if the query failed.
    public static string GetOwner(string name) {
        uint[] info = new uint[StatLxSize / 4];

        using (SafeFileHandle file = CreateFileW(name, ReadAttributesAndEAs, ShareAll, IntPtr.Zero, OpenExisting,
            BackupSemantics, IntPtr.Zero)) {
            int status = NtQueryInformationFile(file, new long[2], info, StatLxSize, FileStatLxInformation);

            if (status != 0)
                return status.ToString("x");
        }

        return String.Format("{0} {1} {2}", info[19], info[20], Convert.ToString(info[21] & 0xFFF, 8));
    }
}
'@

function Wait-BtrfsVolume {
    for ($i = 0; $i -lt 30; $i++) {
        $drives = @([IO.DriveInfo]::GetDrives() | Where-Object { $_.IsReady -and $_.DriveFormat -eq 'Btrfs' })

        if ($drives) { return $drives[0].Name }

        Start-Sleep 1
    }

    throw 'no Btrfs volume'
}

if ((Get-Command btrfs.exe).Source -ne 'C:\opt\volume-drivers\winbtrfs\bin\btrfs.exe') { throw 'btrfs is not in the PATH' }

Initialize-Disk {{disk}} -PartitionStyle GPT

$partition = New-Partition -DiskNumber {{disk}} -UseMaximumSize -AssignDriveLetter

mkbtrfs.exe "$($partition.DriveLetter):" e20 /yes

if ($LASTEXITCODE) { throw "mkbtrfs: $LASTEXITCODE" }

$root = Wait-BtrfsVolume

[IO.File]::WriteAllText("${root}file.txt", 'written by WinBtrfs')
[void][IO.Directory]::CreateDirectory("${root}dir")

'file ' + [Linux]::GetOwner("${root}file.txt")
'dir ' + [Linux]::GetOwner("${root}dir")
