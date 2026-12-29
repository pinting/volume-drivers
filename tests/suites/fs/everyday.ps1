# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F29: does what programs do all day on the volume $V ("P:"). $Tools is the directory of the test tools.
# Prints "ok" or "FAIL" for each step.
$ErrorActionPreference = 'Stop'

Add-Type -AssemblyName System.IO.Compression.FileSystem
Add-Type -AssemblyName Microsoft.VisualBasic

$source = 'C:\wltree'

function Invoke-Step($name, [scriptblock]$body) {
    $watch = [Diagnostics.Stopwatch]::StartNew()

    try {
        & $body | Out-Null
        "ok   $name ({0:n1} s)" -f $watch.Elapsed.TotalSeconds
    } catch {
        "FAIL ${name}: $($_.Exception.Message) (line $($_.InvocationInfo.ScriptLineNumber))"
    }
}

function Assert-That($condition, $otherwise) {
    if (-not $condition) { throw $otherwise }
}

# Runs a program, and throws an exception if the exit code isn't the expected one.
function Invoke-Program($expected, $program) {
    $ErrorActionPreference = 'Continue' # otherwise a line on stderr would cause an exception
    $output = & $program @args 2>&1 | Out-String

    Assert-That ($LASTEXITCODE -eq $expected) "$program ${args}: exit code ${LASTEXITCODE}: $output"
}

function Test-Success([scriptblock]$body) {
    try { & $body | Out-Null } catch { return $false }

    return $true
}

function Wait-Until([scriptblock]$condition) {
    for ($i = 0; $i -lt 75 -and -not (& $condition); $i++) { Start-Sleep -Milliseconds 200 }
}

# Returns the time that a file on $V should have after a program has set it. exFAT rounds this up to the next
# even second.
function Get-StoredTime([DateTime]$time) {
    if (([IO.DriveInfo]$V).DriveFormat -ne 'exFAT') { return $time }

    $unit = 2 * [TimeSpan]::TicksPerSecond

    $time.AddTicks(($unit - $time.Ticks % $unit) % $unit)
}

# Returns the path, size, modification time and hash of each file. $convert can change the times.
function Get-Tree($root, [scriptblock]$convert = { param($time) $time }) {
    $length = (Get-Item -LiteralPath $root).FullName.TrimEnd('\').Length

    Get-ChildItem -LiteralPath $root -Recurse -Force -File | ForEach-Object {
        $time = (& $convert $_.LastWriteTimeUtc).ToString('yyyyMMddHHmmss')
        $hash = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA1).Hash

        '{0}|{1}|{2}|{3}' -f $_.FullName.Substring($length), $_.Length, $time, $hash
    } | Sort-Object
}

function Remove-Times($tree) {
    $tree | ForEach-Object { ($_ -split '\|')[0, 1, 3] -join '|' }
}

function Assert-Same($expected, $found, $what) {
    $differences = @(Compare-Object @($expected) @($found))

    if ($differences) { throw "${what}: $($differences.Count) differences, first: $($differences[0].InputObject)" }
}

function Invoke-Diskpart {
    $script = "$env:TEMP\f29.txt"

    $args | Set-Content $script -Encoding Ascii
    Invoke-Program 0 diskpart.exe /s $script
    Remove-Item $script
}

function Test-Robocopy {
    $back = 'C:\opt\f29back'
    $copied = Get-Tree $source { param($time) Get-StoredTime $time }

    Invoke-Program 1 robocopy.exe $source "$V\copy" /E /COPY:DAT /DCOPY:DAT /R:0 /W:0 /MT:8 /NP
    Assert-Same $copied (Get-Tree "$V\copy") 'the copy'

    # all files already have the correct times and sizes, so there's nothing to do
    Invoke-Program 0 robocopy.exe $source "$V\copy" /MIR /COPY:DAT /DCOPY:DAT /R:0 /W:0 /NP

    robocopy.exe "$V\copy" $back /MIR /COPY:DAT /R:0 /W:0 /NP
    Assert-Same $copied (Get-Tree $back) 'the copy back'
    Remove-Item $back -Recurse -Force
}

function Test-Tar {
    New-Item -ItemType Directory "$V\untar"
    Invoke-Program 0 tar.exe -cf "$V\tree.tar" -C $source dir0 dir1 dir2
    Invoke-Program 0 tar.exe -xf "$V\tree.tar" -C "$V\untar"

    # tar only stores whole seconds
    $extracted = Get-Tree $source { param($time) Get-StoredTime $time.AddTicks(-($time.Ticks % [TimeSpan]::TicksPerSecond)) }

    Assert-Same ($extracted | Where-Object { $_ -match '^\\dir[012]\\' }) (Get-Tree "$V\untar") 'the extracted tree'
}

function Test-Zip {
    [IO.Compression.ZipFile]::CreateFromDirectory("$V\copy\dir0", "$V\dir0.zip")
    [IO.Compression.ZipFile]::ExtractToDirectory("$V\dir0.zip", "$V\unzip")

    Assert-Same (Remove-Times (Get-Tree "$V\copy\dir0")) (Remove-Times (Get-Tree "$V\unzip")) 'the unzipped files'
}

# Saves files like an editor does, by creating a new file followed by ReplaceFile, with and without a backup.
function Test-Saving {
    $document = "$V\document.txt"
    $new = "$document.tmp"
    $backup = "$document.bak"

    [IO.File]::WriteAllText($document, 'version 0')

    $created = [IO.File]::GetCreationTimeUtc($document)

    Start-Sleep -Milliseconds 1100

    for ($i = 1; $i -le 40; $i++) {
        $keep = $i % 2 -eq 1

        [IO.File]::WriteAllText($new, "version $i")
        [IO.File]::Replace($new, $document, $(if ($keep) { $backup } else { [NullString]::Value }))

        Assert-That ([IO.File]::ReadAllText($document) -eq "version $i") "version $i isn't there"
        Assert-That (-not (Test-Path $new)) 'the temporary file stayed'

        if ($keep) {
            Assert-That ([IO.File]::ReadAllText($backup) -eq "version $($i - 1)") "the backup of version $($i - 1)"
        }
    }

    $moved = [Math]::Abs(([IO.File]::GetCreationTimeUtc($document) - $created).TotalSeconds)

    Assert-That ($moved -lt 1) 'the document lost its time of creation'
}

function Test-Programs {
    Copy-Item C:\Windows\System32\cmd.exe, C:\Windows\System32\where.exe, "$Tools\fsx.exe" "$V\"

    for ($i = 0; $i -lt 20; $i++) {
        $said = & "$V\cmd.exe" /c echo hello $i

        Assert-That ($said -eq "hello $i") "cmd.exe said: $said"
    }

    Invoke-Program 0 "$V\fsx.exe" fsx "$V\fsx.bin" 7 500 1000000 "$V\fsx.model"
}

# A program that's running can't be deleted, overwritten or replaced. It's possible to delete a hard link to
# it, as package managers do, and to rename it to make room for a new version, as updaters do.
function Test-RunningProgram {
    $program = "$V\cmd.exe"
    $other = "$V\other.exe"
    $link = "$V\link.exe"
    $old = "$V\cmd.old"
    $process = Start-Process $program '/c ping -n 30 127.0.0.1' -PassThru -WindowStyle Hidden

    Start-Sleep 1
    Copy-Item C:\Windows\System32\where.exe $other

    Assert-That (-not (Test-Success { [IO.File]::Delete($program) })) 'a running program was deleted'
    cmd.exe /c "move /y $other $program >nul 2>nul"
    Assert-That (Test-Path $other) 'a running program was replaced'
    Assert-That (-not (Test-Success { [IO.File]::Create($program).Dispose() })) 'a running program was overwritten'

    if (([IO.DriveInfo]$V).DriveFormat -ne 'exFAT') {
        New-Item -ItemType HardLink $link -Value $program
        [IO.File]::Delete($link)
        Assert-That (-not (Test-Path $link)) "a running program's second name can't be deleted"
    }

    [IO.File]::Move($program, $old)
    Copy-Item C:\Windows\System32\cmd.exe $program
    Assert-That ((& $program /c echo new) -eq 'new') "the program's new version doesn't run"

    cmd.exe /c "taskkill.exe /T /F /PID $($process.Id) >nul 2>nul"
    $process.WaitForExit()
    Wait-Until { Test-Success { [IO.File]::Delete($old) } }
    Assert-That (-not (Test-Path $old)) "the old program can't be deleted after it ended"
}

function Test-VirtualDisk {
    $select = "select vdisk file=$V\disk.vhdx"

    Invoke-Diskpart "create vdisk file=$V\disk.vhdx maximum=300 type=expandable" $select 'attach vdisk' `
        'create partition primary' 'format fs=ntfs quick label=INVHD' 'assign letter=Y'

    Copy-Item "$source\dir1" Y:\ -Recurse

    $inside = Get-Tree Y:\dir1

    Invoke-Diskpart $select 'detach vdisk'
    Invoke-Diskpart $select 'attach vdisk'
    Wait-Until { Test-Path Y:\dir1 }
    Assert-Same $inside (Get-Tree Y:\dir1) 'the files in the virtual disk'
    Invoke-Program 0 chkdsk.exe Y:
    Invoke-Diskpart $select 'detach vdisk'
}

function Test-Notifications {
    $kinds = 'Created', 'Deleted', 'Renamed', 'Changed'
    $seen = @{}

    New-Item -ItemType Directory "$V\watched\sub"

    $watcher = New-Object IO.FileSystemWatcher "$V\watched"
    $watcher.IncludeSubdirectories = $true
    $watcher.InternalBufferSize = 65536

    foreach ($kind in $kinds) { Register-ObjectEvent $watcher $kind -SourceIdentifier "f29$kind" }

    $watcher.EnableRaisingEvents = $true

    for ($i = 0; $i -lt 50; $i++) {
        [IO.File]::WriteAllText("$V\watched\sub\a$i", 'x')
        [IO.File]::Move("$V\watched\sub\a$i", "$V\watched\b$i")
        [IO.File]::Delete("$V\watched\b$i")
    }

    Wait-Until {
        foreach ($notice in Get-Event | Where-Object SourceIdentifier -like 'f29*') {
            $seen["$($notice.SourceEventArgs.ChangeType) $($notice.SourceEventArgs.Name)"] = $true
            Remove-Event -EventIdentifier $notice.EventIdentifier
        }

        $seen['Deleted b49']
    }

    foreach ($kind in $kinds) { Unregister-Event "f29$kind" }

    $watcher.Dispose()

    for ($i = 0; $i -lt 50; $i++) {
        Assert-That $seen["Created sub\a$i"] "nobody was told of the new file $i"
        Assert-That $seen["Deleted b$i"] "nobody was told that file $i was deleted"
    }
}

function Test-RecycleBin {
    $file = "$V\unwanted.txt"

    [IO.File]::WriteAllText($file, 'unwanted')
    [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile($file, 'OnlyErrorDialogs', 'SendToRecycleBin')
    Assert-That (-not (Test-Path $file)) 'the file is still there'
}

# Creates, lists, reads and deletes lots of small files, like when building software.
function Test-SmallFiles {
    $count = 6000

    for ($i = 0; $i -lt $count; $i++) {
        $folder = "$V\obj\d$([Math]::Floor($i / 100))"

        if ($i % 100 -eq 0) { [IO.Directory]::CreateDirectory($folder) }

        [IO.File]::WriteAllText("$folder\f$i.o", "object $i")
    }

    Assert-That (@(Get-ChildItem "$V\obj" -Recurse -File).Count -eq $count) 'files are missing from the listing'

    for ($i = 0; $i -lt $count; $i += 7) {
        $content = [IO.File]::ReadAllText("$V\obj\d$([Math]::Floor($i / 100))\f$i.o")

        Assert-That ($content -eq "object $i") "file $i"
    }

    cmd.exe /c rd /s /q "$V\obj"
    Assert-That (-not (Test-Path "$V\obj")) 'rd /s left something'
}


Invoke-Step 'robocopy' { Test-Robocopy }
Invoke-Step 'tar' { Test-Tar }
Invoke-Step 'zip' { Test-Zip }
Invoke-Step 'save with ReplaceFile' { Test-Saving }
Invoke-Step 'programs run from the volume' { Test-Programs }
Invoke-Step 'a running program' { Test-RunningProgram }
Invoke-Step 'virtual disk' { Test-VirtualDisk }
Invoke-Step 'change notifications' { Test-Notifications }
Invoke-Step 'recycle bin' { Test-RecycleBin }
Invoke-Step 'many small files' { Test-SmallFiles }
'EVERYDAY_DONE'
