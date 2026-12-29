# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# S1: runs four jobs at the same time on the volume $V ("P:") for $Minutes. Each of them prints "SOAK JOB
# rounds=N errors=N".
$ErrorActionPreference = 'Stop'
$source = 'C:\soak_src'
$bigFile = 'C:\soak_big.bin'
$deadline = (Get-Date).AddMinutes($Minutes)

# 1,500 files of 1 KiB to 512 KiB (log-uniform) in 30 directories, and one of 256 MiB. The contents are always
# the same.
function New-Source {
    $random = New-Object System.Random 1234
    $block = New-Object byte[] 1MB

    Remove-Item -Recurse -Force $source -ErrorAction SilentlyContinue

    foreach ($i in 0..1499) {
        $folder = Join-Path $source ('d{0:D2}' -f ($i % 30))
        $content = New-Object byte[] ([int][Math]::Pow(2, 10 + $random.NextDouble() * 9))

        $random.NextBytes($content)
        [IO.Directory]::CreateDirectory($folder) | Out-Null
        [IO.File]::WriteAllBytes((Join-Path $folder ('f{0:D4}.bin' -f $i)), $content)
    }

    $file = [IO.File]::Create($bigFile)

    foreach ($i in 1..256) {
        $random.NextBytes($block)
        $file.Write($block, 0, $block.Length)
    }

    $file.Close()
}

# Functions for all jobs. Each calls Invoke-Rounds with its name and a block that does round number $round.
$common = {
    $ErrorActionPreference = 'Stop'
    $script:errors = 0

    function Write-Problem($text) {
        $script:errors++
        $text
    }

    function Invoke-Rounds($name, [scriptblock]$body) {
        for ($round = 0; (Get-Date) -lt $deadline; $round++) { & $body }

        "SOAK $name rounds=$round errors=$script:errors"
    }
}

$copyTree = {
    param($volume, $deadline, $source)

    $hashes = @{}

    Get-ChildItem -Recurse -File $source | ForEach-Object {
        $hashes[$_.FullName.Substring($source.Length)] = (Get-FileHash $_.FullName).Hash
    }

    Invoke-Rounds 'tree' {
        $copy = "$volume\tree$round"

        robocopy.exe $source $copy /E /MT:8 /NFL /NDL /NJH /NJS /NP | Out-Null

        if ($LASTEXITCODE -ge 8) { Write-Problem "tree ${round}: robocopy exit $LASTEXITCODE" }

        foreach ($name in $hashes.Keys) {
            $file = "$copy$name"

            if (-not (Test-Path -LiteralPath $file) -or (Get-FileHash -LiteralPath $file).Hash -ne $hashes[$name]) {
                Write-Problem "tree ${round}: $name differs or is missing"
            }
        }

        if ($round -ge 2) { Remove-Item -Recurse -Force "$volume\tree$($round - 2)" }
    }
}

$copyBigFile = {
    param($volume, $deadline, $bigFile)

    $hash = (Get-FileHash $bigFile).Hash
    $back = "$env:TEMP\soak_back.bin"

    Invoke-Rounds 'big' {
        $copy = "$volume\big$round.bin"

        Copy-Item $bigFile $copy
        Copy-Item $copy $back -Force

        if ((Get-FileHash $copy).Hash -ne $hash -or (Get-FileHash $back).Hash -ne $hash) {
            Write-Problem "big $round differs"
        }

        if ($round -ge 1) { Remove-Item "$volume\big$($round - 1).bin" }
    }

    Remove-Item $back -ErrorAction SilentlyContinue
}

$changeSmallFiles = {
    param($volume, $deadline)

    $folder = "$volume\churn"

    function Get-FileText($i) { "round $round file $i " + ('x' * ($i * 7)) }

    New-Item -ItemType Directory -Force $folder | Out-Null

    Invoke-Rounds 'churn' {
        foreach ($i in 0..499) { [IO.File]::WriteAllText("$folder\c$i.txt", (Get-FileText $i)) }
        foreach ($i in 0..499) { Rename-Item "$folder\c$i.txt" "r$i.txt" }

        foreach ($i in 0..499) {
            if ([IO.File]::ReadAllText("$folder\r$i.txt") -ne (Get-FileText $i)) {
                Write-Problem "churn ${round}: r$i.txt differs"
            }
        }

        Get-ChildItem $folder -File | Remove-Item
    }
}

$appendToLog = {
    param($volume, $deadline)

    $path = "$volume\log.txt"
    $script:count = 0

    Remove-Item $path -ErrorAction SilentlyContinue

    Invoke-Rounds 'append' {
        # use the names of the options, as otherwise PowerShell can't work out which constructor to call
        $file = [IO.FileStream]::new($path, [IO.FileMode]::Append, [IO.FileAccess]::Write, [IO.FileShare]::Read, 4096,
            [IO.FileOptions]::WriteThrough)

        $writer = New-Object IO.StreamWriter $file

        foreach ($i in 0..199) {
            $writer.WriteLine("line $script:count")
            $script:count++

            if ($i % 20 -eq 0) {
                $writer.Flush()
                $file.Flush($true)
            }
        }

        $writer.Close()

        $lines = [IO.File]::ReadAllLines($path)

        if ($lines.Count -ne $script:count -or $lines[-1] -ne "line $($script:count - 1)") {
            Write-Problem "append ${round}: $($lines.Count) lines, $script:count expected"
        }

        if ($script:count -ge 100000) {
            Remove-Item $path
            $script:count = 0
        }
    }
}

New-Source

$jobs = @(
    (Start-Job $copyTree -InitializationScript $common -ArgumentList $V, $deadline, $source),
    (Start-Job $copyBigFile -InitializationScript $common -ArgumentList $V, $deadline, $bigFile),
    (Start-Job $changeSmallFiles -InitializationScript $common -ArgumentList $V, $deadline),
    (Start-Job $appendToLog -InitializationScript $common -ArgumentList $V, $deadline)
)

$jobs | Wait-Job | Out-Null

foreach ($job in $jobs) { Receive-Job $job 2>&1 | ForEach-Object { "$_" } }

$jobs | Remove-Job
Remove-Item -Recurse -Force $source, $bigFile
