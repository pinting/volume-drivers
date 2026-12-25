$ErrorActionPreference = 'Continue'
$exe  = '{{dir}}\winfsp\winfsp-tests-x64.exe'
$n = 0

foreach ($t in (& $exe --external --resilient --list)) {
    $t = $t.Trim()
    if (-not $t) { continue }
    # (a folder for each: what a test that failed leaves behind would have the others fail too)
    $work = '{{letter}}:\w{0:d2}' -f $n++
    New-Item -ItemType Directory $work | Out-Null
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
