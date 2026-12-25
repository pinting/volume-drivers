# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Tries, as a standard user, to add, change, delete and rename what is in a folder, and to rename the folder's parent, then
# to read a program in it. It prints one line for each of these that went otherwise than for an administrators' folder.
$ErrorActionPreference = 'Stop'
Add-Type -Namespace E19 -Name Logon -MemberDefinition @'
[DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)] public static extern bool LogonUser(string user, string domain, string password, int type, int provider, out IntPtr token);
[DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] static extern Microsoft.Win32.SafeHandles.SafeFileHandle CreateFileW(string name, uint access, int share, IntPtr sa, int disposition, int flags, IntPtr template);
// what renaming a folder needs: DELETE on it, or delete-child on its parent; open files in it don't matter here
public static void OpenToRename(string name) {
	using (var h = CreateFileW(name, 0x10000, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
		int e = Marshal.GetLastWin32Error();
		if (h.IsInvalid) { if (e == 5) throw new UnauthorizedAccessException(name); throw new System.ComponentModel.Win32Exception(e); }
	}
}
'@
# (a running program's file can't be written by anyone: that says nothing about its rights)
cmd /c 'taskkill /F /IM winlukstray.exe >nul 2>&1'
for ($i = 0; $i -lt 20 -and (Get-Process winlukstray -ErrorAction SilentlyContinue); $i++) { Start-Sleep -Milliseconds 500 }
$t = [IntPtr]::Zero
if (-not [E19.Logon]::LogonUser('{{user}}', '.', '{{password}}', 3, 0, [ref]$t)) { throw ('LogonUser: ' + [ComponentModel.Win32Exception]::new().Message) }
$id = [Security.Principal.WindowsIdentity]::new($t)
$d = '{{dir}}'; $p = Split-Path $d; $exe = Join-Path $d '{{exe}}'
$tries = @(
	@(('create a file in ' + $d), { [IO.File]::Create((Join-Path $d 'planted.dll')).Close() }),
	@(('write ' + $exe), { [IO.File]::Open($exe, 'Open', 'Write', 'ReadWrite, Delete').Close() }),
	@(('delete ' + $exe), { [IO.File]::Delete($exe) }),
	@(('rename ' + $d), { [E19.Logon]::OpenToRename($d) }),
	@(('rename ' + $p), { [E19.Logon]::OpenToRename($p) })
)
$out = [Collections.Generic.List[string]]::new()
[Security.Principal.WindowsIdentity]::RunImpersonated($id.AccessToken, [Action]{
	foreach ($x in $tries) {
		try { & $x[1]; $out.Add('ALLOWED: ' + $x[0]) } catch {
			$e = $_.Exception; while ($e.InnerException) { $e = $e.InnerException }
			if ($e -isnot [UnauthorizedAccessException]) { $out.Add('NOT DENIED BUT FAILED: ' + $x[0] + ': ' + $e.Message) }
		}
	}
	try { [IO.File]::ReadAllBytes($exe) | Out-Null } catch { $out.Add('DENIED: reading ' + $exe + ': ' + $_.Exception.Message) }
})
Remove-Item (Join-Path $d 'planted.dll') -Force -ErrorAction SilentlyContinue
$out
