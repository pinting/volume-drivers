# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Formats two adjacent partitions of exactly 64 MB. After this it formats the first one with a label that has
# to be refused, and the second one while there's an open file on it. It prints the offsets of the partitions.
$ErrorActionPreference = 'Stop'

function Format-Btrfs {
    $out = cmd.exe /c "mkbtrfs.exe $args /yes 2>&1" | Out-String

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

Format-Btrfs '{{first}}:' "B$([char]0xFC)ro"
Format-Btrfs '{{second}}:' two
Wait-Volume '{{first}}'
Wait-Volume '{{second}}'
[IO.File]::WriteAllText('{{first}}:\keep.txt', 'kept')
[IO.File]::WriteAllText('{{second}}:\old.txt', 'old')

$ErrorActionPreference = 'Continue'
mkbtrfs.exe '{{first}}:' 'not/allowed' /yes 2>&1 | Out-Null

if (-not $LASTEXITCODE) { throw 'a label with a slash was accepted' }

# the partition below a mounted volume, which would go on writing to it
mkbtrfs.exe '\Device\Harddisk{{disk}}\Partition1' three /yes 2>&1 | Out-Null

if (-not $LASTEXITCODE) { throw 'the partition of a mounted volume was formatted' }

mkbtrfs.exe '{{first}}:' three /yes /nonsense 2>&1 | Out-Null

if (-not $LASTEXITCODE) { throw 'an unknown option looks like a success' }

# without a console
mkbtrfs.exe '{{first}}:' three 2>&1 | Out-Null

if (-not $LASTEXITCODE) { throw 'formatted without asking' }

$ErrorActionPreference = 'Stop'

if ([IO.File]::ReadAllText('{{first}}:\keep.txt') -ne 'kept') { throw 'mkbtrfs refused, but the files are gone' }

$open = [IO.File]::Open('{{second}}:\old.txt', 'Open', 'ReadWrite', 'None')
Format-Btrfs '{{second}}:' two /nodesize:32768
try { $open.Close() } catch { }
Wait-Volume '{{second}}'

if (Test-Path '{{second}}:\old.txt') { throw 'the file is still there after formatting' }

[IO.File]::WriteAllText('{{second}}:\new.txt', 'new')
