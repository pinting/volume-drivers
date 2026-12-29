# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F43: starts another process that writes three files and keeps them open. The handles are closed when it gets
# killed, which is only after the disk has been unplugged.
$script = @'
$r = {{round}}
$share = [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete

$log = New-Object IO.FileStream("{{l}}:\log$r.txt", 'Create', 'Write', $share, 1)

for ($i = 0; $i -lt 100; $i++) {
    $b = [Text.Encoding]::ASCII.GetBytes(('round {0}, line {1:d4}' -f $r, $i) + "`n")
    $log.Write($b, 0, $b.Length)
}

$old = New-Object IO.FileStream("{{l}}:\old.bin", 'Open', 'ReadWrite', $share, 1)
$b = [byte[]](,(65 + $r) * 5000)
[void]$old.Seek(50000 + 10000 * $r, 'Begin')
$old.Write($b, 0, $b.Length)

$big = New-Object IO.FileStream("{{l}}:\big$r.bin", 'Create', 'Write', $share, 1)
$b = [byte[]](,(97 + $r) * 700000)

for ($i = 0; $i -lt 5; $i++) { $big.Write($b, 0, $b.Length) }

Set-Content C:\f43.written 'yes'
Start-Sleep 60
'@

Remove-Item C:\f43.written -ErrorAction SilentlyContinue

$encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($script))
$p = Start-Process powershell -PassThru -WindowStyle Hidden -ArgumentList '-NoProfile', '-EncodedCommand', $encoded

for ($i = 0; $i -lt 300 -and -not (Test-Path C:\f43.written); $i++) { Start-Sleep -Milliseconds 100 }

if (-not (Test-Path C:\f43.written)) { throw 'nothing was written' }

Start-Sleep 3
Set-Content C:\f43.pid $p.Id
