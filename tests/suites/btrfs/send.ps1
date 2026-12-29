# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# Functions used by the scripts of B17. $w is the subvolume, and $R contains random bytes for writing. The
# names are short, as the scripts for the random changes have one line for each change.
$ErrorActionPreference = 'Stop'
$l = '{{l}}'
$w = "${l}:\work"
$R = [IO.File]::ReadAllBytes("${l}:\rand.bin")

Add-Type -Namespace W -Name K -MemberDefinition @'
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
public static extern bool CreateHardLink(string n, string e, IntPtr s);
'@

function Tool {
    $o = & '{{tool}}' @args | Out-String

    if ($o -notmatch '_OK') { throw "btrtest ${args}: $o" }
}

function Fsutil {
    $o = & fsutil.exe @args | Out-String

    if ($LASTEXITCODE) { throw "fsutil ${args}: $o" }
}

function PutData($p, $at, $n, $from) {
    $f = [IO.File]::Open("$w\$p", 'OpenOrCreate', 'ReadWrite')
    $f.Position = $at
    $f.Write($R, $from, $n)
    $f.Close()
}

function SetSize($p, $n) {
    $f = [IO.File]::Open("$w\$p", 'Open', 'ReadWrite')
    $f.SetLength($n)
    $f.Close()
}

function HardLink($p, $to) {
    if (-not [W.K]::CreateHardLink("$w\$p", "$w\$to", 0)) { throw "link $p" }
}

function SymLink($p, $to) {
    $o = cmd.exe /c mklink "$w\$p" $to | Out-String

    if ($LASTEXITCODE) { throw "mklink ${p}: $o" }
}

function MoveTo($p, $to) {
    if ([IO.Directory]::Exists("$w\$p")) {
        [IO.Directory]::Move("$w\$p", "$w\$to")
    } else {
        [IO.File]::Move("$w\$p", "$w\$to")
    }
}

function DeleteAll($p) {
    if ([IO.Directory]::Exists("$w\$p")) {
        [IO.Directory]::Delete("$w\$p", $true)
    } else {
        [IO.File]::Delete("$w\$p")
    }
}

function NewFolder($p) { [void][IO.Directory]::CreateDirectory("$w\$p") }
function SetHidden($p, $on) { [IO.File]::SetAttributes("$w\$p", $(if ($on) { 'Hidden' } else { 'Normal' })) }
function CloneTo($p, $to) { Tool reflink "$w\$p" "$w\$to" }
function SetStream($p, $s, $v) { Tool stream "$w\$p" $s $v }
function DropStream($p, $s) { Tool stream "$w\$p" $s }
