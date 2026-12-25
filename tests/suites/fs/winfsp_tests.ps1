# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F15: runs each of WinFsp's tests on its own, and prints "RESULT NAME OK", "FAIL ..." or "TIMEOUT".
$ErrorActionPreference = 'Continue'
$exe = '{{dir}}\winfsp\winfsp-tests-x64.exe'
$output = '{{dir}}\o.txt'
$errors = '{{dir}}\e.txt'
$number = 0

foreach ($line in (& $exe --external --resilient --list)) {
    $test = $line.Trim()

    if (-not $test) { continue }

    # (a folder for each: what a test that failed leaves behind would have the others fail too)
    $folder = '{{letter}}:\w{0:d2}' -f $number++

    New-Item -ItemType Directory $folder | Out-Null

    $process = Start-Process $exe '--external', '--resilient', $test -WorkingDirectory $folder -NoNewWindow -PassThru `
        -RedirectStandardOutput $output -RedirectStandardError $errors

    if (-not $process.WaitForExit(180000)) {
        Stop-Process -Id $process.Id -Force
        "RESULT $test TIMEOUT"

        continue
    }

    $text = "$(Get-Content $output -Raw)$(Get-Content $errors -Raw)" -replace '\s+', ' '

    if ($text -match ([regex]::Escape($test) + '\.+ OK')) {
        "RESULT $test OK"
    } else {
        "RESULT $test FAIL " + $text.Substring(0, [Math]::Min(300, $text.Length))
    }
}

'DONE'
