$ErrorActionPreference = 'Continue'
$work = '{{letter}}:\wft'
New-Item -ItemType Directory -Force $work | Out-Null
Set-Location $work
$root = '{{dir}}\winfstest\t'

foreach ($f in Get-ChildItem $root -Recurse -Filter *.t | Sort-Object FullName) {
    $rel = $f.FullName.Substring($root.Length + 1).Replace('\', '/')
    $out = & '{{dir}}\python\python.exe' $f.FullName 2>&1
    foreach ($line in $out) {
        if ("$line" -match '^(not )?ok (\d+)(.*)$') {
            $state = if ($Matches[1]) { 'FAIL' } else { 'OK' }
            "TAP $rel $($Matches[2]) $state$($Matches[3])"
        }
    }
    "FILE $rel $LASTEXITCODE"
}
"DONE"
