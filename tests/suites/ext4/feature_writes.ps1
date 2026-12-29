# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# E2: writes to a volume that was created by mke2fs with one of its features. Prints "ERR ..." for each
# operation that has failed, and how many there were.
$ErrorActionPreference = 'Stop'
$volume = '{{letter}}:\'
$folder = "${volume}win"
$random = New-Object Random 2026
$errors = 0

function Invoke-Operation([scriptblock]$body) {
    try { & $body | Out-Null } catch {
        $script:errors++
        "ERR $($_.Exception.Message)"
    }
}

function New-Folder($path) { New-Item -ItemType Directory $path -Force }

function Write-Random($size) {
    $bytes = New-Object byte[] $size

    $random.NextBytes($bytes)
    [IO.File]::WriteAllBytes("$folder\f$size.bin", $bytes)
}

# mklink /H only works on NTFS, ReFS and CSVFS, as it checks the filesystem's name
function Add-Links {
    fsutil.exe hardlink create "$folder\hard.bin" "$folder\f4096.bin"

    if ($LASTEXITCODE) { throw 'fsutil hardlink' }

    cmd.exe /c mklink "$folder\sym.txt" 'd1\d2\d3\moved.txt'

    if ($LASTEXITCODE) { throw 'mklink' }
}

function Set-Sizes {
    $file = [IO.File]::Open("$folder\f65537.bin", 'Open', 'ReadWrite')

    $file.SetLength(10000)
    $file.SetLength(200000)
    $file.Close()
}

function Remove-NewFolder {
    New-Folder "$folder\gone\x\y"

    foreach ($i in 1..20) { [IO.File]::WriteAllText("$folder\gone\x\y\$i", 'z') }

    Remove-Item -Recurse "$folder\gone"
}

# Which file comes first depends on the volume's random hash seed. It can be the one with a name ending in
# dots, which only works using a \\?\ path (Remove-Item also fails for this on NTFS). It can also be a device
# node created by debugfs, which has no permissions at all. This makes it read-only, and so it can't be
# deleted without removing that attribute first.
function Remove-FirstFile {
    $name = (Get-ChildItem $volume -File -Force | Select-Object -First 1).Name
    $path = "\\?\$volume$name"

    [IO.File]::SetAttributes($path, 'Normal')
    [IO.File]::Delete($path)

    if ((Get-ChildItem $volume -File -Force).Name -ccontains $name) { throw "still there after deleting it: $name" }
}

function Rename-FirstFolder {
    Get-ChildItem $volume -Directory -Force |
        Where-Object Name -NotIn 'lost+found', 'win', '$RECYCLE.BIN' |
        Select-Object -First 1 |
        Rename-Item -NewName 'renamed by windows'
}

Invoke-Operation { New-Folder "$folder\d1\d2\d3" }

foreach ($size in 0, 1, 4095, 4096, 65537, 300001) { Invoke-Operation { Write-Random $size } }

Invoke-Operation { [IO.File]::AppendAllText("$folder\f1.bin", 'appended') }
Invoke-Operation { [IO.File]::WriteAllText("$folder\a.txt", 'hello') }
Invoke-Operation { Rename-Item "$folder\a.txt" 'A.TXT' }
Invoke-Operation { Move-Item "$folder\A.TXT" "$folder\d1\d2\d3\moved.txt" }
Invoke-Operation { Add-Links }
Invoke-Operation { Set-Sizes }
Invoke-Operation { foreach ($i in 1..300) { [IO.File]::WriteAllText("$folder\d1\many_$i.txt", "$i") } }
Invoke-Operation { for ($i = 3; $i -le 300; $i += 3) { Remove-Item "$folder\d1\many_$i.txt" } }
Invoke-Operation { Remove-NewFolder }
Invoke-Operation { Remove-FirstFile }
Invoke-Operation { Rename-FirstFolder }
"ERRORS=$errors"
