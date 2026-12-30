# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Writes files to several volumes until there's a file {{file}}.stop, and keeps one open on each of them. Prints the
# letter, name and SHA-256 of each file.
$ErrorActionPreference = 'Stop'

$letters = '{{letters}}'.ToCharArray()
$random = New-Object Random 1
$sha = [Security.Cryptography.SHA256]::Create()
$data = New-Object byte[] 200000
$open = @{}
$all = @{}

foreach ($l in $letters) {
    $open[$l] = New-Object IO.FileStream "${l}:\open.bin", 'Create', 'ReadWrite', 'None', 4096, 'WriteThrough'
    $all[$l] = New-Object IO.MemoryStream
}

for ($i = 0; $i -lt 200 -and -not (Test-Path '{{file}}.stop'); $i++) {
    foreach ($l in $letters) {
        $random.NextBytes($data)
        [IO.File]::WriteAllBytes("${l}:\file$i.bin", $data)
        "$l file$i.bin " + [BitConverter]::ToString($sha.ComputeHash($data)).Replace('-', '')
        $open[$l].Write($data, 0, 5000)
        $all[$l].Write($data, 0, 5000)
    }

    if ($i -eq 1) { [void](New-Item '{{file}}.started') }

    Start-Sleep -Milliseconds 100
}

while (-not (Test-Path '{{file}}.stop')) { Start-Sleep -Milliseconds 100 }

foreach ($l in $letters) {
    $open[$l].Close()
    "$l open.bin " + [BitConverter]::ToString($sha.ComputeHash($all[$l].ToArray())).Replace('-', '')
}
