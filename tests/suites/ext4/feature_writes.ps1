$ErrorActionPreference = 'Continue'
$errs = 0
function TryOp([scriptblock]$fn) {
    try { & $fn } catch { $script:errs++; "ERR " + $_.Exception.Message }
}

$vol = '{{letter}}:\'
$work = $vol + 'win'
TryOp { New-Item -ItemType Directory "$work\d1\d2\d3" -Force -ErrorAction Stop | Out-Null }

$rng = New-Object Random 2026
foreach ($size in 0, 1, 4095, 4096, 65537, 300001) {
    TryOp {
        $buf = New-Object byte[] $size
        $rng.NextBytes($buf)
        [IO.File]::WriteAllBytes("$work\f$size.bin", $buf)
    }
}
TryOp { [IO.File]::AppendAllText("$work\f1.bin", 'appended') }
TryOp { [IO.File]::WriteAllText("$work\a.txt", 'hello') }
TryOp { Rename-Item "$work\a.txt" 'A.TXT' -ErrorAction Stop }
TryOp { Move-Item "$work\A.TXT" "$work\d1\d2\d3\moved.txt" -ErrorAction Stop }
# (not mklink /H, which refuses every file system but NTFS, ReFS and CSVFS by its name)
TryOp { fsutil hardlink create "$work\hard.bin" "$work\f4096.bin" | Out-Null; if ($LASTEXITCODE) { throw 'fsutil hardlink' } }
TryOp { cmd /c mklink "$work\sym.txt" "d1\d2\d3\moved.txt" | Out-Null; if ($LASTEXITCODE) { throw 'mklink' } }
TryOp {
    $f = [IO.File]::Open("$work\f65537.bin", 'Open', 'ReadWrite')
    $f.SetLength(10000)
    $f.SetLength(200000)
    $f.Close()
}
TryOp { 1..300 | ForEach-Object { [IO.File]::WriteAllText("$work\d1\many_$_.txt", "$_") } }
TryOp { 1..300 | Where-Object { $_ % 3 -eq 0 } | ForEach-Object { Remove-Item "$work\d1\many_$_.txt" -ErrorAction Stop } }
TryOp {
    New-Item -ItemType Directory "$work\gone\x\y" -Force -ErrorAction Stop | Out-Null
    1..20 | ForEach-Object { [IO.File]::WriteAllText("$work\gone\x\y\$_", 'z') }
    Remove-Item -Recurse "$work\gone" -ErrorAction Stop
}
# Which file is first depends on the volume's random hash seed: it may be the one whose name ends in dots,
# which only a \\?\ path keeps (Remove-Item fails on it on NTFS too), or a device node of debugfs', which has
# no permissions at all and is read-only thus, and like any read-only file isn't deleted as such.
TryOp {
    $first = (Get-ChildItem $vol -File -Force | Select-Object -First 1).Name
    [IO.File]::SetAttributes('\\?\' + $vol + $first, 'Normal')
    [IO.File]::Delete('\\?\' + $vol + $first)
    if ((Get-ChildItem $vol -File -Force).Name -ccontains $first) { throw "still there after deleting it: $first" }
}
TryOp {
    Get-ChildItem $vol -Directory -Force |
        Where-Object { $_.Name -ne 'lost+found' -and $_.Name -ne 'win' -and $_.Name -ne '$RECYCLE.BIN' } |
        Select-Object -First 1 |
        Rename-Item -NewName 'renamed by windows' -ErrorAction Stop
}
"ERRORS=$errs"
