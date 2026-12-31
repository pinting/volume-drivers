# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Formats two adjacent partitions of exactly 64 MB, one with the options written as those of mkext4 and one with
# those of WinBtrfs. Then it tries what has to be refused, and formats the second one again. It prints the
# offsets of the partitions.
$ErrorActionPreference = 'Stop'

function Format-Btrfs {
    $out = cmd.exe /c "mkbtrfs.exe $args --yes 2>&1" | Out-String

    if ($LASTEXITCODE) { throw "mkbtrfs $($args): $out" }
}

function Wait-Volume($letter) {
    for ($i = 0; $i -lt 30 -and -not (Test-Path "${letter}:\"); $i++) { Start-Sleep 1 }

    if (-not (Test-Path "${letter}:\")) { throw "no volume $letter after formatting" }
}

Initialize-Disk {{disk}} -PartitionStyle MBR

foreach ($letter in '{{first}}', '{{second}}') {
    "offset " + (New-Partition -DiskNumber {{disk}} -Size 64MB -DriveLetter $letter).Offset
}

Format-Btrfs 'disk{{disk}}p1' --label "B$([char]0xFC)ro" --csum xxhash
Format-Btrfs '{{second}}:' two
Wait-Volume '{{first}}'
Wait-Volume '{{second}}'
[IO.File]::WriteAllText('{{first}}:\keep.txt', 'kept')
[IO.File]::WriteAllText('{{second}}:\old.txt', 'old')

# Everything that has to be refused, with exit code 1 for wrong arguments and 2 for the rest.
function Assert-Refused($code, $why) {
    $ErrorActionPreference = 'Continue'
    $out = mkbtrfs.exe @args 2>&1 | Out-String

    if ($LASTEXITCODE -ne $code -or $out -notlike "*$why*") {
        throw "mkbtrfs $($args): exit code $LASTEXITCODE, expected $code and '$why': $out"
    }
}

$open = [IO.File]::Open('{{second}}:\old.txt', 'Open', 'ReadWrite', 'None')
Assert-Refused 1 'no slashes' '{{first}}:' --label 'not/allowed' --yes
Assert-Refused 1 'Unknown' '{{first}}:' three /yes /nonsense
Assert-Refused 1 'No label' '{{first}}:' --yes --label
Assert-Refused 1 'usage'
Assert-Refused 1 'sector size' '{{first}}:' --sectorsize 131072 --yes
Assert-Refused 1 'sector size' '{{first}}:' --sectorsize 5000 --yes
Assert-Refused 1 'node size' '{{first}}:' --nodesize 2048 --yes
Assert-Refused 1 'node size' '{{first}}:' --sectorsize 32768 --nodesize 16384 --yes
Assert-Refused 1 'recognize' 'disk{{disk}}x' --yes
Assert-Refused 2 'nobody to ask' '{{first}}:' --label three
Assert-Refused 2 'is in use' '{{second}}:' --label two --yes
Assert-Refused 2 'has partitions' 'disk{{disk}}' --yes
Assert-Refused 2 'Windows needs' 'C:' --yes
# the partition below a mounted volume, which would go on writing to it
Assert-Refused 2 'is in use' 'disk{{disk}}p1' --yes
Assert-Refused 2 'is in use' '\Device\Harddisk{{disk}}\Partition1' --yes
Assert-Refused 2 'Could not open' 'disk{{disk}}p9' --yes
$open.Close()

if ([IO.File]::ReadAllText('{{first}}:\keep.txt') -ne 'kept') { throw 'mkbtrfs refused, but the files are gone' }
if ([IO.File]::ReadAllText('{{second}}:\old.txt') -ne 'old') { throw 'mkbtrfs refused, but the open file is gone' }

# sectors that are larger than the default size of a node
Format-Btrfs '{{second}}:' two /sectorsize:32768
Wait-Volume '{{second}}'
[IO.File]::WriteAllText('{{second}}:\large.txt', 'large')
if ([IO.File]::ReadAllText('{{second}}:\large.txt') -ne 'large') { throw 'large sectors: the file is wrong' }

Format-Btrfs '{{second}}:' two /nodesize:32768
Wait-Volume '{{second}}'

if (Test-Path '{{second}}:\old.txt') { throw 'the file is still there after formatting' }

[IO.File]::WriteAllText('{{second}}:\new.txt', 'new')
