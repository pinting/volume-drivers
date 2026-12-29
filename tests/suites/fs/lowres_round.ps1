# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F17: does a round of reading and writing while Windows is low on memory. Failures are allowed and get
# printed. Each step is tried several times, as mounting needs the most memory.
$ErrorActionPreference = 'Stop'
$written = '{{l}}:\w.bin'

function Get-Hash($bytes) {
    [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($bytes)).Replace('-', '').ToLower()
}

function Invoke-Attempts($failure, $step) {
    for ($attempt = 1; ; $attempt++) {
        try { return & $step } catch { $message = $_.Exception.Message }

        if ($attempt -eq 1) { $first = $message }
        if ($attempt -eq 8 -or $message -match 'ould not find file') { break }
    }

    if ($message -eq $first) { "${failure}: $message" } else { "${failure}: $message (first: $first)" }
}

function Write-File($bytes) {
    $file = New-Object IO.FileStream $written, 'Create', 'Write', 'None'

    try {
        $file.Write($bytes, 0, $bytes.Length)
        $file.Flush($true)
    } finally {
        $file.Dispose()
    }
}

for ($i = 0; $i -lt 60 -and -not [IO.Directory]::Exists('{{l}}:\'); $i++) { Start-Sleep -Milliseconds 50 }

Invoke-Attempts 'XFAIL' { "X=$(Get-Hash ([IO.File]::ReadAllBytes('{{l}}:\x.bin')))" }
Invoke-Attempts 'WFAIL' { "W=$(Get-Hash ([IO.File]::ReadAllBytes($written)))" }

$bytes = New-Object byte[] 4194304

(New-Object Random {{i}}).NextBytes($bytes)

Invoke-Attempts 'WRITEFAIL' {
    Write-File $bytes
    "WRITTEN=$(Get-Hash $bytes)"
}
