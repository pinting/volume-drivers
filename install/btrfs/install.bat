@echo off
rem SPDX-License-Identifier: LGPL-2.1-or-later
rem Copyright (C) 2026 Denes Tornyi
rem
rem Installs the test-signed WinBtrfs next to this script.
setlocal EnableExtensions DisableDelayedExpansion

set "SELF_BAT=%~f0"
set "SELF_ARGS="
set "SRC_DIR=%~dp0"
set "ELEVATED="
set "LINUX_UID="
set "USER_SID="
:next_arg
if "%~1"=="" goto args_done
if /I "%~1"=="--elevated" (
    set "ELEVATED=1"
) else if /I "%~1"=="--uid" (
    set "LINUX_UID=%~2"
    set "SELF_ARGS= --uid %~2"
    shift
) else if /I "%~1"=="--sid" (
    set "USER_SID=%~2"
    shift
) else (
    echo Usage: install.bat [--uid N]
    echo   --uid N   the Linux user and group that own the files you create on btrfs ^(asked for if left out^)
    exit /b 1
)
shift
goto next_arg
:args_done

rem whose files: the user that runs this, not the one that UAC may ask for
if not defined USER_SID for /f %%S in ('powershell -NoProfile -Command "[Security.Principal.WindowsIdentity]::GetCurrent().User.Value"') do set "USER_SID=%%S"
if not defined USER_SID (
    echo Error: no SID for the current user.
    exit /b 1
)
set "SELF_ARGS=%SELF_ARGS% --sid %USER_SID%"

net session >nul 2>&1
if errorlevel 1 (
    if defined ELEVATED (
        echo Error: Administrator privileges are required.
        exit /b 1
    )
    echo Requesting Administrator privileges...
    powershell -NoProfile -Command "$q = [char]34; $p = Start-Process -FilePath $env:ComSpec -ArgumentList ('/c ' + $q + $q + $env:SELF_BAT + $q + ' --elevated' + $env:SELF_ARGS + $q) -Verb RunAs -Wait -PassThru; exit $p.ExitCode"
    exit /b
)

call :install
set "RC=%errorlevel%"
rem the window that UAC opened closes at the end
if defined ELEVATED pause
exit /b %RC%

:install
set "INSTALL_DIR=%SystemDrive%\opt\winbtrfs"
set "SERVICE=HKLM\SYSTEM\CurrentControlSet\Services\btrfs"

for %%F in (btrfs.inf btrfs-vol.inf amd64\btrfs.sys amd64\shellbtrfs.dll amd64\ubtrfs.dll amd64\mkbtrfs.exe uninstall.bat) do (
    if not exist "%SRC_DIR%%%F" (
        echo Error: missing "%SRC_DIR%%%F"
        exit /b 1
    )
)

rem uninstalled, but still running: what is installed now would go with the old service
sc config btrfs start= system >nul 2>&1
if errorlevel 1072 if not errorlevel 1073 (
    echo Error: WinBtrfs was uninstalled, but is only removed at the next restart.
    echo Restart Windows, then run install.bat again.
    exit /b 1
)

set "DEFAULT_UID=1000"
for /f "tokens=3" %%V in ('reg query "%SERVICE%\Mappings" /v %USER_SID% 2^>nul ^| findstr /C:"%USER_SID%"') do set /a "DEFAULT_UID=%%V"
call :ask_uid %DEFAULT_UID% btrfs || exit /b 1
call :test_signing || exit /b 1

echo Installing WinBtrfs files to %INSTALL_DIR%...
if not exist "%INSTALL_DIR%\amd64" mkdir "%INSTALL_DIR%\amd64"
call :lock_dir "%INSTALL_DIR%" || exit /b 1
if /I not "%SRC_DIR%"=="%INSTALL_DIR%\" (
    for %%F in (btrfs.inf btrfs-vol.inf uninstall.bat) do copy /Y "%SRC_DIR%%%F" "%INSTALL_DIR%\%%F" >nul || exit /b 1
    for %%F in (btrfs.sys shellbtrfs.dll ubtrfs.dll mkbtrfs.exe) do copy /Y "%SRC_DIR%amd64\%%F" "%INSTALL_DIR%\amd64\%%F" >nul || exit /b 1
)

rem Windows takes the volume devices' driver (btrfs-vol.inf) only with a catalog signed by somebody
rem it trusts: a certificate made here, whose private key is deleted once the catalog is signed
echo Signing the driver package...
powershell -NoProfile -Command ^
    "$ErrorActionPreference = 'Stop'; $dir = $env:INSTALL_DIR; $subject = 'CN=WinBtrfs on ' + $env:COMPUTERNAME;" ^
    "$tmp = Join-Path $env:TEMP ('btrfs-' + [guid]::NewGuid() + '.cat'); $cat = Join-Path $dir 'btrfs.cat';" ^
    "if (Test-Path $cat) { Remove-Item $cat };" ^
    "New-FileCatalog -Path $dir -CatalogFilePath $tmp -CatalogVersion 2.0 | Out-Null;" ^
    "foreach ($s in 'My', 'Root', 'TrustedPublisher') { Get-ChildItem ('Cert:\LocalMachine\' + $s) | Where-Object { $_.Subject -eq $subject } | Remove-Item };" ^
    "$c = New-SelfSignedCertificate -Type CodeSigningCert -Subject $subject -CertStoreLocation Cert:\LocalMachine\My -KeyExportPolicy NonExportable -NotAfter (Get-Date).AddYears(10);" ^
    "try { foreach ($s in 'Root', 'TrustedPublisher') { $st = New-Object Security.Cryptography.X509Certificates.X509Store $s, 'LocalMachine'; $st.Open('ReadWrite'); $st.Add((New-Object Security.Cryptography.X509Certificates.X509Certificate2 (,$c.RawData))); $st.Close() };" ^
    "  $r = Set-AuthenticodeSignature $tmp $c -HashAlgorithm SHA256; if ($r.Status -ne 'Valid') { throw $r.StatusMessage }" ^
    "} finally { Remove-Item ('Cert:\LocalMachine\My\' + $c.Thumbprint) -DeleteKey };" ^
    "Move-Item $tmp $cat"
if errorlevel 1 (
    echo Error: signing the driver package failed.
    exit /b 1
)

echo Installing WinBtrfs driver via INF...
rem left over from uninstall.bat if no administrator has logged on since: it would remove the device at the next logon
reg delete "HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\RunOnce" /v WinBtrfs /f >nul 2>&1
pnputil /add-driver "%INSTALL_DIR%\btrfs-vol.inf" >nul
if errorlevel 1 (
    echo Error: Windows refused btrfs-vol.inf.
    exit /b 1
)
rem as a device driver's, the INF would have Windows ask for a restart right here: it needn't be one
findstr /V /B "Class CatalogFile" "%INSTALL_DIR%\btrfs.inf" > "%INSTALL_DIR%\btrfs-setup.inf" || exit /b 1
rem (no quotes around the path: with them InstallHinfSection does nothing, and says so nowhere)
rundll32.exe setupapi.dll,InstallHinfSection DefaultInstall.NTamd64 128 %INSTALL_DIR%\btrfs-setup.inf
del "%INSTALL_DIR%\btrfs-setup.inf"

sc query btrfs >nul 2>&1
if errorlevel 1 (
    echo Error: installing btrfs.inf did not register the btrfs service.
    exit /b 1
)
for %%F in (drivers\btrfs.sys shellbtrfs.dll ubtrfs.dll mkbtrfs.exe) do (
    if not exist "%SystemRoot%\System32\%%F" (
        echo Error: installing btrfs.inf did not copy %%F.
        exit /b 1
    )
)

rem the user, and Administrators, who own what elevated programs create
for %%K in (Mappings GroupMappings) do for %%S in (%USER_SID% S-1-5-32-544) do (
    reg add "%SERVICE%\%%K" /v %%S /t REG_DWORD /d %LINUX_UID% /f >nul || exit /b 1
)
rem (WinBtrfs' own default, Users are group 100, which it adds only if there is no GroupMappings)
reg add "%SERVICE%\GroupMappings" /v S-1-5-32-545 /t REG_DWORD /d 100 /f >nul || exit /b 1

echo WinBtrfs installation complete. Restart Windows to start the driver.
echo Uninstaller saved to %INSTALL_DIR%\uninstall.bat
exit /b 0

rem Asks for LINUX_UID; %1 is what Enter means.
:ask_uid
if not defined LINUX_UID (
    echo Files created on %~2 will belong to a Linux user ^(their permissions are 644, directories' 755^).
    set /p "LINUX_UID=Linux user id [%~1]: "
)
if not defined LINUX_UID set "LINUX_UID=%~1"
set LINUX_UID | findstr /R /X /C:"LINUX_UID=0" /C:"LINUX_UID=[1-9][0-9]*" >nul
if errorlevel 1 (
    echo Error: not a Linux user id.
    exit /b 1
)
exit /b 0

rem Only administrators may change what is in %1, which elevated programs use (the driver
rem package it signs and installs, the uninstaller): a folder made in C:\ lets every user write
rem in it, and rename it with its parent. Its parent keeps what it gives its other folders, but
rem not the right to rename them.
:lock_dir
for %%P in ("%~1\..") do set "LOCK_PARENT=%%~fP"
set "LOCK_DIR=%~1"
powershell -NoProfile -Command ^
    "$d = $env:LOCK_DIR; $p = $env:LOCK_PARENT; $sid = [Security.Principal.SecurityIdentifier];" ^
    "$ok = @('S-1-5-18', 'S-1-5-32-544', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464');" ^
    "try { $ok += @(Get-LocalGroupMember -SID S-1-5-32-544 -ErrorAction Stop | ForEach-Object { $_.SID.Value }) } catch { };" ^
    "foreach ($f in $p, $d) { if ((Get-Item -LiteralPath $f -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { Write-Host ('Error: ' + $f + ' is a link, not a folder.'); exit 1 } };" ^
    "$bad = @(Get-ChildItem -LiteralPath $d -Recurse -Force | Where-Object { $o = $null; try { $o = (Get-Acl -LiteralPath $_.FullName).GetOwner($sid).Value } catch { }; ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -or $ok -notcontains $o } | ForEach-Object FullName);" ^
    "if ($bad) { Write-Host 'Error: an administrator did not put these here; programs that run as administrator could load them:'; $bad | ForEach-Object { Write-Host ('  ' + $_) }; Write-Host 'Check and remove them, then run install.bat again.'; exit 1 }"
if errorlevel 1 exit /b 1
icacls "%LOCK_PARENT%" /setowner *S-1-5-32-544 /Q >nul || exit /b 1
icacls "%LOCK_PARENT%" /inheritance:r /grant:r *S-1-5-18:(OI)(CI)F *S-1-5-32-544:(OI)(CI)F *S-1-5-32-545:(OI)(CI)RX *S-1-5-11:(OI)(CI)(IO)M *S-1-3-0:(OI)(CI)(IO)F /Q >nul || exit /b 1
icacls "%LOCK_DIR%" /setowner *S-1-5-32-544 /T /C /Q >nul || exit /b 1
icacls "%LOCK_DIR%" /inheritance:r /grant:r *S-1-5-18:(OI)(CI)F *S-1-5-32-544:(OI)(CI)F *S-1-5-32-545:(OI)(CI)RX /Q >nul || exit /b 1
rem what is in it takes the folder's rights only (an empty folder: nothing to do)
icacls "%LOCK_DIR%\*" /reset /T /C /Q >nul 2>&1
exit /b 0

rem Sets RESTART if Windows isn't running with test signing yet.
:test_signing
set "RESTART="
reg query "HKLM\SYSTEM\CurrentControlSet\Control" /v SystemStartOptions 2>nul | findstr /I /C:"TESTSIGNING" >nul
if errorlevel 1 set "RESTART=1"
if defined RESTART (
    rem (0: protection is on; -1, which "if errorlevel" takes for success, that it is off)
    manage-bde -status %SystemDrive% -protectionaserrorlevel >nul 2>&1 && (
        echo Error: BitLocker protects %SystemDrive% and would ask for its recovery key after this change.
        echo Suspend it until the next restart, then run install.bat again:
        echo   manage-bde -protectors -disable %SystemDrive%
        exit /b 1
    )
)
bcdedit /set testsigning on >nul 2>&1
if errorlevel 1 (
    echo Error: Windows refused to turn on test signing.
    echo Turn off Secure Boot in the firmware settings, then run install.bat again.
    exit /b 1
)
if defined RESTART echo Turned on test signing.
exit /b 0
