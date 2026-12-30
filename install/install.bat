@echo off
rem SPDX-License-Identifier: LGPL-2.1-or-later
rem Copyright (C) 2026 Denes Tornyi
rem
rem Runs the install.bat of each driver in the directories next to this script. They install to
rem C:\opt\volume-drivers, where this puts the common uninstall.bat.
setlocal EnableExtensions DisableDelayedExpansion

set "SELF_BAT=%~f0"
set "SELF_ARGS="
set "SRC_DIR=%~dp0"
set "ELEVATED="
set "LINUX_UID="
set "FILE_MODE="
set "DIR_MODE="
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
) else if /I "%~1"=="--file-mode" (
    set "FILE_MODE=%~2"
    set "SELF_ARGS=%SELF_ARGS% --file-mode %~2"
    shift
) else if /I "%~1"=="--dir-mode" (
    set "DIR_MODE=%~2"
    set "SELF_ARGS=%SELF_ARGS% --dir-mode %~2"
    shift
) else if /I "%~1"=="--sid" (
    set "USER_SID=%~2"
    shift
) else if /I "%~1"=="--allow-removable" (
    set "ALLOW_REMOVABLE=1"
    set "SELF_ARGS=%SELF_ARGS% --allow-removable"
) else if /I "%~1"=="--no-removable" (
    set "ALLOW_REMOVABLE=0"
    set "SELF_ARGS=%SELF_ARGS% --no-removable"
) else if exist "%~dp0%~1\install.bat" (
    set "DRIVERS=%DRIVERS% %~1"
    set "SELF_ARGS=%SELF_ARGS% %~1"
) else (
    echo Usage: install.bat [luks] [ext4] [btrfs] [--uid N] [--file-mode MODE] [--dir-mode MODE]
    echo                    [--allow-removable ^| --no-removable]
    echo   luks ext4 btrfs     the drivers to install ^(all of them if left out^)
    echo   --uid N             the Linux user and group that own the files you create
    echo   --file-mode MODE    the permissions of new files, as chmod takes them ^(644^)
    echo   --dir-mode MODE     the permissions of new folders ^(755^)
    echo   --allow-removable   use USB and other removable disks, too
    echo   --no-removable      leave them alone
    echo The settings that are left out are asked for.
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
rem the window opened by UAC closes when we exit
if defined ELEVATED pause
exit /b %RC%

:install
echo Experimental drivers, provided as is, with NO WARRANTY: they can crash Windows and destroy
echo data. The authors are not liable for any damage ^(see README.txt^). Back up first.
echo.
set "PARAMS=HKLM\SYSTEM\CurrentControlSet\Services\winext4\Parameters"
set "SERVICE=HKLM\SYSTEM\CurrentControlSet\Services\btrfs"
set "WINLUKS=HKLM\SYSTEM\CurrentControlSet\Services\winluks\Parameters"

rem use the current settings as the defaults
set "DEFAULT_UID=0"
set /a "DEFAULT_FILE_MODE=0644, DEFAULT_DIR_MODE=0755"
set "DEFAULT_REMOVABLE=0"
sc query btrfs >nul 2>&1 && set "DEFAULT_REMOVABLE=1"
sc query winext4 >nul 2>&1 && set "DEFAULT_REMOVABLE=1"
call :reg_dword DEFAULT_REMOVABLE "%WINLUKS%" AllowRemovable
call :reg_dword DEFAULT_UID "%SERVICE%\Mappings" %USER_SID%
call :reg_dword DEFAULT_UID "%PARAMS%" DefaultUid
for %%K in ("%SERVICE%" "%PARAMS%") do (
    call :reg_dword DEFAULT_FILE_MODE %%K DefaultFileMode
    call :reg_dword DEFAULT_DIR_MODE %%K DefaultDirMode
    call :reg_dword DEFAULT_REMOVABLE %%K AllowRemovable
)
if "%DEFAULT_UID%"=="0" set "DEFAULT_UID=1000"
if %DEFAULT_FILE_MODE% LSS 0 set /a "DEFAULT_FILE_MODE=0644"
if %DEFAULT_DIR_MODE% LSS 0 set /a "DEFAULT_DIR_MODE=0755"

set "ASK_OWNER="
for %%D in (%DRIVERS%) do if /I not "%%D"=="luks" set "ASK_OWNER=1"
if defined ASK_OWNER (
    call :ask_uid %DEFAULT_UID% "ext4 and btrfs" || exit /b 1
    call :ask_mode FILE_MODE %DEFAULT_FILE_MODE% files || exit /b 1
    call :ask_mode DIR_MODE %DEFAULT_DIR_MODE% folders || exit /b 1
)
call :ask_removable %DEFAULT_REMOVABLE%
set "REMOVABLE_FLAG=--no-removable"
if "%ALLOW_REMOVABLE%"=="1" set "REMOVABLE_FLAG=--allow-removable"

set "FAILED="
for %%D in (%DRIVERS%) do (
    echo.
    echo ===== %%D
    call :install_%%D
    if errorlevel 1 call set "FAILED=%%FAILED%% %%D"
)
rem The installers of the drivers have made this folder, and let only administrators change it.
set "ROOT_DIR=%SystemDrive%\opt\volume-drivers"
set "INSTALLED="
for %%D in (winluks winext4 winbtrfs) do if exist "%ROOT_DIR%\%%D\uninstall.bat" set "INSTALLED=1"
if defined INSTALLED if /I not "%SRC_DIR%"=="%ROOT_DIR%\" (
    copy /Y "%SRC_DIR%uninstall.bat" "%ROOT_DIR%\uninstall.bat" >nul || set "FAILED=%FAILED% uninstall.bat"
)
echo.
if defined FAILED (
    echo Error: not installed:%FAILED%
    exit /b 1
)
echo Done. Restart Windows to start the drivers.
echo To remove them again, run %ROOT_DIR%\uninstall.bat.
exit /b 0

:install_luks
call "%SRC_DIR%luks\install.bat" %REMOVABLE_FLAG%
exit /b
:install_ext4
call "%SRC_DIR%ext4\install.bat" --uid %LINUX_UID% --file-mode %FILE_MODE% --dir-mode %DIR_MODE% %REMOVABLE_FLAG%
exit /b
:install_btrfs
call "%SRC_DIR%btrfs\install.bat" --uid %LINUX_UID% --file-mode %FILE_MODE% --dir-mode %DIR_MODE% %REMOVABLE_FLAG% --sid %USER_SID%
exit /b

rem Asks for LINUX_UID. %1 is the default.
:ask_uid
if not defined LINUX_UID (
    echo Files created on %~2 will belong to a Linux user, with permissions as on Linux.
    set /p "LINUX_UID=Linux user id [%~1]: "
    echo.
)
if not defined LINUX_UID set "LINUX_UID=%~1"
set LINUX_UID | findstr /R /X /C:"LINUX_UID=0" /C:"LINUX_UID=[1-9][0-9]*" >nul
if errorlevel 1 (
    echo Error: not a Linux user id.
    exit /b 1
)
exit /b 0

rem Asks for %1, the permissions of new %3 in octal as for chmod. %2 is the default.
:ask_mode
set /a "MODE=((%~2>>6)&7)*100+((%~2>>3)&7)*10+(%~2&7)"
set "MODE=00%MODE%"
set "MODE=%MODE:~-3%"
if not defined %~1 (
    set /p "%~1=Permissions of new %~3 [%MODE%]: "
    echo.
)
if not defined %~1 set "%~1=%MODE%"
set %~1 | findstr /R /X /C:"%~1=[0-7][0-7][0-7]" /C:"%~1=0[0-7][0-7][0-7]" >nul
if errorlevel 1 (
    echo Error: not permissions as chmod takes them ^(such as %MODE%^).
    exit /b 1
)
exit /b 0

rem Sets ALLOW_REMOVABLE to 1 or 0. %1 is the default.
:ask_removable
if defined ALLOW_REMOVABLE exit /b 0
set "ALLOW_REMOVABLE=%~1"
set "ANSWER="
echo USB and other removable disks can lose data if they are pulled out without being removed safely.
if "%~1"=="1" (set /p "ANSWER=Use them, too? [Y/n]: ") else set /p "ANSWER=Use them, too? [y/N]: "
echo.
if not defined ANSWER exit /b 0
set ANSWER | findstr /I /R /X /C:"ANSWER=y" /C:"ANSWER=yes" >nul && set "ALLOW_REMOVABLE=1"
set ANSWER | findstr /I /R /X /C:"ANSWER=n" /C:"ANSWER=no" >nul && set "ALLOW_REMOVABLE=0"
exit /b 0

rem Sets %1 to the number in value %3 of the registry key %2, if it exists.
:reg_dword
for /f "tokens=3" %%V in ('reg query "%~2" /v "%~3" 2^>nul ^| findstr /C:"REG_DWORD"') do set /a "%~1=%%V"
exit /b 0
