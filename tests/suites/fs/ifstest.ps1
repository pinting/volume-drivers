$ErrorActionPreference = 'Continue'
Set-Location '{{dir}}'
Remove-Item -Force '{{dir}}\{{tag}}.*' -ErrorAction SilentlyContinue
$argsList = @('{{letter}}:') + ('{{args}}' -split ' ') + @('/n', '{{dir}}\{{tag}}.log') + ('{{excl}}' -split ' ' | Where-Object { $_ })
$p = Start-Process -FilePath '{{dir}}\ifstest.exe' -ArgumentList $argsList -WorkingDirectory '{{dir}}' -PassThru -WindowStyle Hidden `
    -RedirectStandardOutput '{{dir}}\{{tag}}.out' -RedirectStandardError '{{dir}}\{{tag}}.err'
$null = $p.Handle

$deadline = (Get-Date).AddMilliseconds({{ms}})
$lastLen = -1
$since = Get-Date
while (-not $p.WaitForExit(30000)) {
    $len = (Get-Item '{{dir}}\{{tag}}.log' -ErrorAction SilentlyContinue).Length
    if ($len -ne $lastLen) {
        $lastLen = $len
        $since = Get-Date
    }
    if (((Get-Date) - $since).TotalMinutes -ge {{stallmin}}) {
        Stop-Process -Id $p.Id -Force
        $p.WaitForExit(60000) | Out-Null
        "IFSTEST STALLED"
        exit
    }
    if ((Get-Date) -gt $deadline) {
        Stop-Process -Id $p.Id -Force
        "IFSTEST TIMEOUT"
        exit
    }
}
"IFSTEST EXIT $($p.ExitCode)"
