$ErrorActionPreference = 'Stop'
function Get-Sha($path) {
    $h = [Security.Cryptography.SHA256]::Create()
    [BitConverter]::ToString($h.ComputeHash([IO.File]::ReadAllBytes($path))).Replace('-', '').ToLower()
}
# failures are allowed: each step is tried a few times (the mount takes the most memory)
function Attempt($name, $step) {
    for ($k = 1; ; $k++) {
        try { & $step; return } catch {
            $m = "$($_.Exception.Message)"; if ($k -eq 1) { $first = $m }
            if ($k -eq 8 -or $m -match 'ould not find file') { if ($k -gt 1 -and $first -ne $m) { "${name}: $m (first: $first)" } else { "${name}: $m" }; return }
        }
    }
}
for ($k = 0; $k -lt 60 -and -not [IO.Directory]::Exists('{{l}}:\'); $k++) { Start-Sleep -Milliseconds 50 }
Attempt 'XFAIL' { "X=$(Get-Sha '{{l}}:\x.bin')" }
Attempt 'WFAIL' { "W=$(Get-Sha '{{l}}:\w.bin')" }
$buf = New-Object byte[] 4194304
(New-Object Random {{i}}).NextBytes($buf)
Attempt 'WRITEFAIL' {
    $fs = New-Object IO.FileStream('{{l}}:\w.bin', 'Create', 'Write', 'None')
    try { $fs.Write($buf, 0, $buf.Length); $fs.Flush($true) } finally { $fs.Dispose() }
    "WRITTEN=$([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($buf)).Replace('-', '').ToLower())"
}
