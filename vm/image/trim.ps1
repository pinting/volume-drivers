# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
#
# Runs once in the test VM's new Windows ("wlvm image") before its disk becomes the base image. Makes those
# changes that are only possible while Windows is running.
$ErrorActionPreference = 'Continue'
function Step($what) { "== $((Get-Date).ToString('HH:mm:ss')) $what" }

Step 'the administrator: a password that stays valid, and a logon at every start'
Set-LocalUser -Name admin -PasswordNeverExpires $true
$k = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
Set-ItemProperty $k AutoAdminLogon '1'
Set-ItemProperty $k DefaultUserName 'admin'
Set-ItemProperty $k DefaultPassword 'KvmTest123!'
Remove-ItemProperty $k AutoLogonCount -ErrorAction SilentlyContinue
# don't start the desktop, as the session is only for programs started by the tests, one of which can be
# Explorer
Set-ItemProperty $k Shell 'cmd.exe /c exit'
Set-ItemProperty $k AutoRestartShell 0 -Type DWord
Set-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\System' DisableLogonBackgroundImage 1 -Type DWord

Step 'power'
powercfg /hibernate off
foreach ($t in 'monitor', 'standby', 'disk', 'hibernate') { powercfg /change "$t-timeout-ac" 0 }

Step 'apps'
# some are part of Windows and can't be removed
$ProgressPreference = 'SilentlyContinue'
Get-AppxProvisionedPackage -Online | ForEach-Object { [void](Remove-AppxProvisionedPackage -Online -AllUsers -PackageName $_.PackageName -ErrorAction SilentlyContinue) }
Get-AppxPackage -AllUsers | Where-Object { -not $_.NonRemovable -and -not $_.IsFramework } | Remove-AppxPackage -AllUsers -ErrorAction SilentlyContinue

Step 'optional parts'
$gone = 'App.StepsRecorder', 'Browser.InternetExplorer', 'Hello.Face', 'Language.Handwriting', 'Language.OCR', 'Language.Speech',
    'Language.TextToSpeech', 'MathRecognizer', 'Media.WindowsMediaPlayer', 'Microsoft.Wallpapers', 'Microsoft.Windows.Wifi',
    'Microsoft.Windows.Ethernet.Client.Realtek', 'Microsoft.Windows.Ethernet.Client.Vmware', 'Microsoft.Windows.MSPaint',
    'Microsoft.Windows.PowerShell.ISE', 'Microsoft.Windows.Sense', 'Microsoft.Windows.SnippingTool', 'OneCoreUAP.OneSync',
    'OpenSSH.Client', 'Print.Management', 'DirectX.Configuration'
Get-WindowsCapability -Online | Where-Object { $c = $_; $c.State -eq 'Installed' -and ($gone | Where-Object { $c.Name.StartsWith($_) }) } |
    ForEach-Object { [void](Remove-WindowsCapability -Online -Name $_.Name -ErrorAction SilentlyContinue) }
Get-WindowsOptionalFeature -Online | Where-Object { $_.State -eq 'Enabled' -and $_.FeatureName -match 'Print|MediaPlay|WorkFolders|RemoteDesktop|MSRDC|SearchEngine' } |
    ForEach-Object { [void](Disable-WindowsOptionalFeature -Online -NoRestart -FeatureName $_.FeatureName -ErrorAction SilentlyContinue) }

Step 'scheduled tasks'
Get-ScheduledTask | Where-Object State -ne 'Disabled' | Disable-ScheduledTask -ErrorAction SilentlyContinue | Out-Null
"left: " + (@(Get-ScheduledTask | Where-Object State -ne 'Disabled' | ForEach-Object TaskName) -join ', ')

Step '.NET: compile now what would be compiled later, when Windows thinks nobody is there'
foreach ($n in "$env:windir\Microsoft.NET\Framework64\v4.0.30319\ngen.exe", "$env:windir\Microsoft.NET\Framework\v4.0.30319\ngen.exe") {
    & $n executeQueuedItems /nologo | Select-Object -Last 1
}

Step 'services that came back'
foreach ($l in Get-Content C:\wl\services-off.txt) {
    $n = ($l -split '\s+')[0]
    if (-not $n -or $n.StartsWith('#')) { continue }
    $p = "HKLM:\SYSTEM\CurrentControlSet\Services\$n"
    if ((Test-Path $p) -and (Get-ItemProperty $p).Start -ne 4) {
        Set-ItemProperty $p Start 4 -Type DWord -ErrorAction SilentlyContinue
        "off again: $n (now $((Get-ItemProperty $p).Start))"
    }
}

# if this one is disabled the logon screen waits for it forever
Set-ItemProperty HKLM:\SYSTEM\CurrentControlSet\Services\TextInputManagementService Start 2 -Type DWord

Step 'symbols, for the debugger to work without a network'
$sys = "$env:windir\System32"
$files = @("$sys\ntoskrnl.exe", "$sys\hal.dll", "$sys\ntdll.dll", "$sys\ci.dll", "$sys\win32k.sys") +
    ('fltMgr', 'ntfs', 'exfat', 'fastfat', 'classpnp', 'disk', 'partmgr', 'volmgr', 'volsnap', 'mountmgr', 'storport', 'stornvme', 'storahci',
     'usbstor', 'uaspstor', 'usbxhci', 'vhdmp', 'crashdmp', 'srv2', 'srvnet', 'mrxsmb', 'mrxsmb20', 'rdbss', 'wcifs', 'bindflt', 'luafv', 'fileinfo',
     'wof', 'cldflt', 'bfs', 'acpi', 'pci', 'ksecdd', 'cng', 'tcpip', 'ndis', 'mup', 'wdfilter' | ForEach-Object { "$sys\drivers\$_.sys" })
$have = @($files | Where-Object { Test-Path $_ })
# the debugger can open a driver's file like a dump, and then downloads the symbols for it
foreach ($f in $have) {
    $o = & C:\wl\dbg\cdb.exe -z $f -y 'srv*C:\wl\sym*https://msdl.microsoft.com/download/symbols' -c '.reload /f; lm; q' 2>&1 | Out-String
    if ($o -notmatch 'pdb symbols') { "no symbols: $f" }
}
"symbols: $((Get-ChildItem C:\wl\sym -Recurse -File | Measure-Object Length -Sum).Sum / 1MB) MiB of $($have.Count) files"
"DONE"
