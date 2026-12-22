# Test F29, on the volume $V ("P:"); $Tools: the test tools' directory. Each step prints "ok" or "FAIL".
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem

function Step($name, [scriptblock]$body) {
    $t = [Diagnostics.Stopwatch]::StartNew()
    try {
        $r = & $body
        "ok   $name ({0:n1} s) $r" -f $t.Elapsed.TotalSeconds
    } catch {
        "FAIL $name`: $($_.Exception.Message) (line $($_.InvocationInfo.ScriptLineNumber))"
    }
}
function Need($cond, $what) { if (-not $cond) { throw $what } }

# every file's path, size, time of change and hash
function Tree($root) {
    $n = (Get-Item -LiteralPath $root).FullName.TrimEnd('\').Length
    Get-ChildItem -LiteralPath $root -Recurse -Force -File | ForEach-Object {
        '{0}|{1}|{2}|{3}' -f $_.FullName.Substring($n), $_.Length, $_.LastWriteTimeUtc.ToString('yyyyMMddHHmmss'), (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA1).Hash
    } | Sort-Object
}
function Same($a, $b, $what) {
    $d = Compare-Object @($a) @($b)
    Need (-not $d) "$what`: $(@($d).Count) differences, first: $(@($d)[0].InputObject)"
}

$src = 'C:\wltree'
$want = Tree $src

Step 'robocopy' {
    robocopy $src "$V\copy" /E /COPY:DAT /DCOPY:DAT /R:0 /W:0 /MT:8 /NP | Out-Null
    Need ($LASTEXITCODE -eq 1) "exit code $LASTEXITCODE"
    Same $want (Tree "$V\copy") 'the copy'
    # everything has the times and sizes it was given: nothing to do
    $log = robocopy $src "$V\copy" /MIR /COPY:DAT /DCOPY:DAT /R:0 /W:0 /NP
    Need ($LASTEXITCODE -eq 0) "the second run had something to do (exit code $LASTEXITCODE): $($log -join ' ')"
    robocopy "$V\copy" C:\opt\f29back /MIR /COPY:DAT /R:0 /W:0 /NP | Out-Null
    Same $want (Tree 'C:\opt\f29back') 'the copy back'
    Remove-Item C:\opt\f29back -Recurse -Force
}

Step 'tar' {
    Push-Location $src
    tar.exe -cf "$V\tree.tar" dir0 dir1 dir2 2>&1 | Out-Null
    Pop-Location
    Need ($LASTEXITCODE -eq 0) "creating: exit code $LASTEXITCODE"
    mkdir "$V\untar" | Out-Null
    tar.exe -xf "$V\tree.tar" -C "$V\untar"
    Need ($LASTEXITCODE -eq 0) "extracting: exit code $LASTEXITCODE"
    Same ($want | Where-Object { $_ -match '^\\dir[012]\\' }) (Tree "$V\untar") 'the extracted tree'
}

Step 'zip' {
    [IO.Compression.ZipFile]::CreateFromDirectory("$V\copy\dir0", "$V\dir0.zip")
    [IO.Compression.ZipFile]::ExtractToDirectory("$V\dir0.zip", "$V\unzip")
    $a = Tree "$V\copy\dir0" | ForEach-Object { ($_ -split '\|')[0, 1, 3] -join '|' }
    $b = Tree "$V\unzip" | ForEach-Object { ($_ -split '\|')[0, 1, 3] -join '|' }
    Same $a $b 'the unzipped files'
}

# how editors save: a new file, then ReplaceFile, with and without a backup
Step 'save with ReplaceFile' {
    $f = "$V\document.txt"
    [IO.File]::WriteAllText($f, 'version 0')
    $created = [IO.File]::GetCreationTimeUtc($f)
    Start-Sleep -Milliseconds 1100
    for ($i = 1; $i -le 40; $i++) {
        [IO.File]::WriteAllText("$f.tmp", "version $i")
        [IO.File]::Replace("$f.tmp", $f, $(if ($i % 2) { "$f.bak" } else { [NullString]::Value }))
        Need ([IO.File]::ReadAllText($f) -eq "version $i") "version $i isn't there"
        Need (-not (Test-Path "$f.tmp")) 'the temporary file stayed'
        if ($i % 2) { Need ([IO.File]::ReadAllText("$f.bak") -eq "version $($i - 1)") "the backup of version $($i - 1)" }
    }
    Need ([Math]::Abs(([IO.File]::GetCreationTimeUtc($f) - $created).TotalSeconds) -lt 1) 'the document lost its time of creation'
}

Step 'programs run from the volume' {
    Copy-Item C:\Windows\System32\cmd.exe, C:\Windows\System32\where.exe, "$Tools\fsx.exe" "$V\"
    for ($i = 0; $i -lt 20; $i++) {
        $r = & "$V\cmd.exe" /c echo hello $i
        Need ($r -eq "hello $i") "cmd.exe said: $r"
    }
    & "$V\fsx.exe" fsx "$V\fsx.bin" 7 500 1000000 "$V\fsx.model" | Out-Null
    Need ($LASTEXITCODE -eq 0) "fsx.exe: exit code $LASTEXITCODE"
    # a running program can't be deleted, and can be renamed away and replaced (updaters do this)
    $p = Start-Process "$V\cmd.exe" '/c ping -n 30 127.0.0.1' -PassThru -WindowStyle Hidden
    Start-Sleep 1
    $gone = $true; try { [IO.File]::Delete("$V\cmd.exe") } catch { $gone = $false }
    Need (-not $gone) 'a running program was deleted'
    # ... nor overwritten or replaced; another name of it may go (package managers link programs)
    Copy-Item C:\Windows\System32\where.exe "$V\other.exe"
    cmd.exe /c "move /y $V\other.exe $V\cmd.exe >nul 2>nul"
    Need (Test-Path "$V\other.exe") 'a running program was replaced'
    $over = $true; try { [IO.File]::Create("$V\cmd.exe").Dispose() } catch { $over = $false }
    Need (-not $over) 'a running program was overwritten'
    if (([IO.DriveInfo]$V).DriveFormat -ne 'exFAT') {
        New-Item -ItemType HardLink "$V\link.exe" -Value "$V\cmd.exe" | Out-Null
        [IO.File]::Delete("$V\link.exe")
        Need (-not (Test-Path "$V\link.exe")) "a running program's second name can't be deleted"
    }
    [IO.File]::Move("$V\cmd.exe", "$V\cmd.old")
    Copy-Item C:\Windows\System32\cmd.exe "$V\cmd.exe"
    Need ((& "$V\cmd.exe" /c echo new) -eq 'new') "the program's new version doesn't run"
    taskkill.exe /T /F /PID $p.Id 2>&1 | Out-Null
    $p.WaitForExit()
    for ($i = 0; $i -lt 50 -and (Test-Path "$V\cmd.old"); $i++) { try { [IO.File]::Delete("$V\cmd.old") } catch { Start-Sleep -Milliseconds 200 } }
    Need (-not (Test-Path "$V\cmd.old")) "the old program can't be deleted after it ended"
}

Step 'virtual disk' {
    $vhd = "$V\disk.vhdx"
    $dp = "$env:TEMP\f29.txt"
    "create vdisk file=$vhd maximum=300 type=expandable`nselect vdisk file=$vhd`nattach vdisk`ncreate partition primary`nformat fs=ntfs quick label=INVHD`nassign letter=Y" | Set-Content $dp -Encoding Ascii
    $log = diskpart.exe /s $dp
    Need ($LASTEXITCODE -eq 0) "diskpart: $($log -join ' ')"
    Copy-Item "$src\dir1" Y:\ -Recurse
    $inside = Tree Y:\dir1
    "select vdisk file=$vhd`ndetach vdisk" | Set-Content $dp -Encoding Ascii
    $log = diskpart.exe /s $dp
    Need ($LASTEXITCODE -eq 0) "detaching: $($log -join ' ')"
    "select vdisk file=$vhd`nattach vdisk" | Set-Content $dp -Encoding Ascii
    $log = diskpart.exe /s $dp
    Need ($LASTEXITCODE -eq 0) "attaching again: $($log -join ' ')"
    for ($i = 0; $i -lt 50 -and -not (Test-Path Y:\dir1); $i++) { Start-Sleep -Milliseconds 200 }
    Same $inside (Tree Y:\dir1) 'the files in the virtual disk'
    $log = chkdsk.exe Y:
    Need ($LASTEXITCODE -eq 0) "chkdsk of the virtual disk: $($log -join ' ')"
    "select vdisk file=$vhd`ndetach vdisk" | Set-Content $dp -Encoding Ascii
    diskpart.exe /s $dp | Out-Null
    Remove-Item $dp
}

Step 'change notifications' {
    mkdir "$V\watched\sub" | Out-Null
    $w = New-Object IO.FileSystemWatcher "$V\watched"
    $w.IncludeSubdirectories = $true
    $w.InternalBufferSize = 65536
    foreach ($e in 'Created', 'Deleted', 'Renamed', 'Changed') { Register-ObjectEvent $w $e -SourceIdentifier "f29$e" }
    $w.EnableRaisingEvents = $true
    for ($i = 0; $i -lt 50; $i++) {
        [IO.File]::WriteAllText("$V\watched\sub\a$i", 'x')
        [IO.File]::Move("$V\watched\sub\a$i", "$V\watched\b$i")
        [IO.File]::Delete("$V\watched\b$i")
    }
    $seen = @{}
    $end = (Get-Date).AddSeconds(15)
    do {
        Start-Sleep -Milliseconds 300
        Get-Event | Where-Object SourceIdentifier -like 'f29*' | ForEach-Object {
            $seen[$_.SourceEventArgs.ChangeType.ToString() + ' ' + $_.SourceEventArgs.Name] = 1
            Remove-Event -EventIdentifier $_.EventIdentifier
        }
    } until ($seen['Deleted b49'] -or (Get-Date) -gt $end)
    foreach ($e in 'Created', 'Deleted', 'Renamed', 'Changed') { Unregister-Event "f29$e" }
    $w.Dispose()
    for ($i = 0; $i -lt 50; $i++) {
        Need $seen["Created sub\a$i"] "nobody was told of the new file $i"
        Need $seen["Deleted b$i"] "nobody was told that file $i was deleted"
    }
}

Step 'recycle bin' {
    Add-Type -AssemblyName Microsoft.VisualBasic
    [IO.File]::WriteAllText("$V\unwanted.txt", 'unwanted')
    [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile("$V\unwanted.txt", 'OnlyErrorDialogs', 'SendToRecycleBin')
    Need (-not (Test-Path "$V\unwanted.txt")) 'the file is still there'
}

# a build: many small files made, read, some replaced, all removed
Step 'many small files' {
    $n = 6000
    mkdir "$V\obj" | Out-Null
    for ($i = 0; $i -lt $n; $i++) {
        if ($i % 100 -eq 0) { mkdir "$V\obj\d$($i / 100)" | Out-Null }
        [IO.File]::WriteAllText("$V\obj\d$([Math]::Floor($i / 100))\f$i.o", "object $i")
    }
    Need (@(Get-ChildItem "$V\obj" -Recurse -File).Count -eq $n) 'files are missing from the listing'
    for ($i = 0; $i -lt $n; $i += 7) { Need ([IO.File]::ReadAllText("$V\obj\d$([Math]::Floor($i / 100))\f$i.o") -eq "object $i") "file $i" }
    cmd.exe /c rd /s /q "$V\obj"
    Need (-not (Test-Path "$V\obj")) "rd /s left something"
}
'EVERYDAY_DONE'
