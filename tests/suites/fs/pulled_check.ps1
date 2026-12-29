# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi

# F43: reads the files written by pulled_write.ps1 after the disk has been unplugged.
function Is($what, $ok) { if (-not $ok) { "$what isn't what was written" } }

$r = {{round}}
$text = ''

for ($i = 0; $i -lt 100; $i++) { $text += ('round {0}, line {1:d4}' -f $r, $i) + "`n" }

$log = "{{l}}:\log$r.txt"
Is 'the log' ((Test-Path $log) -and [IO.File]::ReadAllText($log) -ceq $text)

$b = [IO.File]::ReadAllBytes('{{l}}:\old.bin')
$written = [string]::new([char](65 + $r), 5000)
$found = [Text.Encoding]::ASCII.GetString($b, 50000 + 10000 * $r, 5000)
Is 'the old file' ($b.Length -eq 100000 -and $found -ceq $written)

$big = "{{l}}:\big$r.bin"
$b = if (Test-Path $big) { [IO.File]::ReadAllBytes($big) } else { @() }
$written = [string]::new([char](97 + $r), 3500000)
Is "the big file ($($b.Length) bytes)" ($b.Length -eq 3500000 -and [Text.Encoding]::ASCII.GetString($b) -ceq $written)

'DONE'
