# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F14: runs Microsoft's IFS test kit until it has finished, hasn't printed anything for too long, or has run
# out of time.
$ErrorActionPreference = 'Continue'
$log = '{{dir}}\{{tag}}.log'

Set-Location '{{dir}}'
Remove-Item -Force '{{dir}}\{{tag}}.*' -ErrorAction SilentlyContinue

$excluded = '{{excl}}' -split ' ' | Where-Object { $_ }
$arguments = @('{{letter}}:') + ('{{args}}' -split ' ') + @('/n', $log) + $excluded

$process = Start-Process '{{dir}}\ifstest.exe' $arguments -WorkingDirectory '{{dir}}' -PassThru -WindowStyle Hidden `
    -RedirectStandardOutput '{{dir}}\{{tag}}.out' -RedirectStandardError '{{dir}}\{{tag}}.err'

$null = $process.Handle # without this we don't get the exit code later
$deadline = (Get-Date).AddMilliseconds({{ms}})
$size = -1

while (-not $process.WaitForExit(30000)) {
    $now = Get-Date
    $newSize = (Get-Item $log -ErrorAction SilentlyContinue).Length

    if ($newSize -ne $size) {
        $size = $newSize
        $changed = $now
    }

    $stalled = ($now - $changed).TotalMinutes -ge {{stallmin}}

    if ($stalled -or $now -gt $deadline) {
        Stop-Process -Id $process.Id -Force
        $process.WaitForExit(60000) | Out-Null

        if ($stalled) { 'IFSTEST STALLED' } else { 'IFSTEST TIMEOUT' }

        exit
    }
}

"IFSTEST EXIT $($process.ExitCode)"
