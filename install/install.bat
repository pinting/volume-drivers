@echo off
rem SPDX-License-Identifier: LGPL-2.1-or-later
rem Copyright (C) 2026 Denes Tornyi
rem
rem Runs the install.bat of the drivers in the folders next to this script.
setlocal EnableExtensions DisableDelayedExpansion

set "SELF_BAT=%~f0"
set "SELF_ARGS="
set "SRC_DIR=%~dp0"
set "ELEVATED="
set "LINUX_UID="
set "USER_SID="
set "ALLOW_REMOVABLE="
set "DRIVERS="
:next_arg
if "%~1"=="" goto args_done
if /I "%~1"=="--elevated" (
    set "ELEVATED=1"
) else if /I "%~1"=="--uid" (
    set "LINUX_UID=%~2"
    set "SELF_ARGS=%SELF_ARGS% --uid %~2"
    shift
) else if /I "%~1"=="--sid" (
    set "USER_SID=%~2"
    shift
) else if /I "%~1"=="--allow-removable" (
    set "ALLOW_REMOVABLE=--allow-removable"
    set "SELF_ARGS=%SELF_ARGS% --allow-removable"
) else if exist "%~dp0%~1\install.bat" (
    set "DRIVERS=%DRIVERS% %~1"
    set "SELF_ARGS=%SELF_ARGS% %~1"
) else (
    echo Usage: install.bat [luks] [ext4] [btrfs] [--uid N] [--allow-removable]
    echo   luks ext4 btrfs     the drivers to install ^(all of them if left out^)
    echo   --uid N             the Linux user and group that own the files you create ^(asked for if left out^)
    echo   --allow-removable   WinLUKS: open containers on USB and removable disks, too
    exit /b 1
)
shift
goto next_arg
:args_done
if not defined DRIVERS set "DRIVERS=ext4 btrfs luks"

if not defined USER_SID for /f %%S in ('powershell -NoProfile -Command "[Security.Principal.WindowsIdentity]::GetCurrent().User.Value"') do set "USER_SID=%%S"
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
echo Experimental drivers, provided as is, with NO WARRANTY: they can crash Windows and destroy
echo data. The authors are not liable for any damage ^(see README.txt^). Back up first.
echo.
set "ASK_UID="
for %%D in (%DRIVERS%) do if /I not "%%D"=="luks" set "ASK_UID=1"
if defined ASK_UID call :ask_uid 1000 "ext4 and btrfs" || exit /b 1

set "FAILED="
for %%D in (%DRIVERS%) do (
    echo.
    echo ===== %%D
    call :install_%%D
    if errorlevel 1 call set "FAILED=%%FAILED%% %%D"
)
echo.
if defined FAILED (
    echo Error: not installed:%FAILED%
    exit /b 1
)
echo Done. Restart Windows to start the drivers.
exit /b 0

:install_luks
call "%SRC_DIR%luks\install.bat" %ALLOW_REMOVABLE%
exit /b
:install_ext4
call "%SRC_DIR%ext4\install.bat" --uid %LINUX_UID%
exit /b
:install_btrfs
call "%SRC_DIR%btrfs\install.bat" --uid %LINUX_UID% --sid %USER_SID%
exit /b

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
