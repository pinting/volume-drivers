# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
#
# Runs after trim.ps1 and a restart: throws away what the removed parts, Setup and the logs left on C:.
$ErrorActionPreference = 'Continue'
$ProgressPreference = 'SilentlyContinue'
Dism.exe /Online /Cleanup-Image /StartComponentCleanup /ResetBase /Quiet
"DISM: $LASTEXITCODE"
Remove-Item "$env:windir\SoftwareDistribution\*", "$env:windir\Temp\*", "$env:TEMP\*", "$env:windir\Prefetch\*", "$env:windir\Logs\CBS\*",
    "$env:windir\Panther\*", C:\PerfLogs, C:\inetpub -Recurse -Force -ErrorAction SilentlyContinue
vssadmin delete shadows /all /quiet | Out-Null
fsutil usn deletejournal /d C: | Out-Null
Optimize-Volume -DriveLetter C -ReTrim
foreach ($log in 'System', 'Application', 'Security', 'Setup') { wevtutil clear-log $log }

"DONE"
