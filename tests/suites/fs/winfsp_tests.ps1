$ErrorActionPreference = 'Continue'
$exe  = '{{dir}}\winfsp\winfsp-tests-x64.exe'
$work = '{{letter}}:\wfs'
New-Item -ItemType Directory -Force $work | Out-Null

foreach ($t in (& $exe --external --resilient --list)) {
    $t = $t.Trim()
    if (-not $t) { continue }
    Remove-Item -Recurse -Force "$work\*" -ErrorAction SilentlyContinue
    $p = Start-Process -FilePath $exe -ArgumentList '--external', '--resilient', $t `
        -WorkingDirectory $work -NoNewWindow -PassThru `
        -RedirectStandardOutput '{{dir}}\o.txt' -RedirectStandardError '{{dir}}\e.txt'
    if (-not $p.WaitForExit(180000)) {
        Stop-Process -Id $p.Id -Force
        "RESULT $t TIMEOUT"
        continue
    }
    $out = "$(Get-Content '{{dir}}\o.txt' -Raw)$(Get-Content '{{dir}}\e.txt' -Raw)"
    if ($out -match ([regex]::Escape($t) + '\.+ OK')) {
        "RESULT $t OK"
    } else {
        $flat = $out -replace '\s+', ' '
        "RESULT $t FAIL " + $flat.Substring(0, [Math]::Min(300, $flat.Length))
    }
}
"DONE"
