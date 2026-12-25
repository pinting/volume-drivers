# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Makes a volume with mkbtrfs.exe on a new disk, and prints the owner and the mode of a new file and a new folder.
$ErrorActionPreference = 'Stop'
Initialize-Disk {{disk}} -PartitionStyle GPT
$p = New-Partition -DiskNumber {{disk}} -UseMaximumSize -AssignDriveLetter
$l = $p.DriveLetter
mkbtrfs.exe "${l}:" e20
if ((Get-Command btrfs.exe).Source -ne 'C:\opt\bin\btrfs.exe') { throw 'btrfs is not in the PATH' }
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
