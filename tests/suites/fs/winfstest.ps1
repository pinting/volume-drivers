# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F15: runs winfstest's scripts. Prints "TAP SCRIPT NUMBER OK|FAIL..." for each check and "FILE SCRIPT
# EXITCODE" for each script.
$ErrorActionPreference = 'Continue'
$work = '{{letter}}:\wft'
$root = '{{dir}}\winfstest\t'

New-Item -ItemType Directory -Force $work | Out-Null
Set-Location $work

foreach ($file in Get-ChildItem $root -Recurse -Filter *.t | Sort-Object FullName) {
    $name = $file.FullName.Substring($root.Length + 1).Replace('\', '/')

    foreach ($line in (& '{{dir}}\python\python.exe' $file.FullName 2>&1)) {
        if ("$line" -notmatch '^(not )?ok (\d+)(.*)$') { continue }

        $state = if ($Matches[1]) { 'FAIL' } else { 'OK' }

        "TAP $name $($Matches[2]) $state$($Matches[3])"
    }

    "FILE $name $LASTEXITCODE"
}

'DONE'
