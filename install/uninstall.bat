@echo off
rem SPDX-License-Identifier: LGPL-2.1-or-later
rem Copyright (C) 2026 Denes Tornyi
rem
rem Runs the uninstaller of each driver that is installed. install.bat puts a copy of this into C:\opt\bin
rem as uninstall-volume-drivers.bat, for those who delete the folder with the installer.
setlocal EnableExtensions DisableDelayedExpansion

set "SELF_BAT=%~f0"
set "SELF_ARGS="
set "ELEVATED="
set "TEST_SIGNING="
:next_arg
if "%~1"=="" goto args_done
if /I "%~1"=="--elevated" (
    set "ELEVATED=1"
) else if /I "%~1"=="--keep-test-signing" (
    set "TEST_SIGNING=keep"
    set "SELF_ARGS=%SELF_ARGS% --keep-test-signing"
) else if /I "%~1"=="--no-test-signing" (
    set "TEST_SIGNING=off"
    set "SELF_ARGS=%SELF_ARGS% --no-test-signing"
) else (
    echo Usage: %~nx0 [--no-test-signing ^| --keep-test-signing]
    echo   --no-test-signing     turn off Windows' test signing mode, too
    echo   --keep-test-signing   leave it on, for other test-signed drivers
    echo What is left out is asked for.
    exit /b 1
)
shift
goto next_arg
:args_done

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

set "INSTALL_DIR=%SystemDrive%\opt\bin"
call :uninstall
set "RC=%errorlevel%"
rem the window opened by UAC closes when we exit
if defined ELEVATED pause
if not "%RC%"=="0" exit /b 1
if /I not "%~f0"=="%INSTALL_DIR%\uninstall-volume-drivers.bat" (
    if exist "%INSTALL_DIR%\uninstall-volume-drivers.bat" del /F /Q "%INSTALL_DIR%\uninstall-volume-drivers.bat" >nul 2>&1
    exit /b 0
)
rem The installed copy deletes itself. The goto ends the batch file, and the rest of the line has
rem already been read.
(goto) 2>nul & del /F /Q "%~f0" & ver >nul

:uninstall
rem WinLUKS comes first, as it refuses while containers are open. The volumes in them need the other two.
set "FAILED="
for %%D in (winluks winext4 winbtrfs) do (
    if exist "%INSTALL_DIR%\uninstall-%%D.bat" (
        echo.
        echo ===== %%D
        cmd /c ""%INSTALL_DIR%\uninstall-%%D.bat""
        if errorlevel 1 (
            echo.
            echo Error: %%D was not uninstalled.
            exit /b 1
        )
    )
)
echo.
call :test_signing
echo Done. Restart Windows to finish.
exit /b 0

:test_signing
reg query "HKLM\SYSTEM\CurrentControlSet\Control" /v SystemStartOptions 2>nul | findstr /I /C:"TESTSIGNING" >nul
if errorlevel 1 if not "%TEST_SIGNING%"=="off" exit /b 0
if defined TEST_SIGNING goto test_signing_chosen
set "TEST_SIGNING=off"
set "ANSWER="
echo Windows is in test signing mode, which these drivers needed. Others that are test-signed need it, too.
set /p "ANSWER=Turn it off? [Y/n]: "
echo.
if not defined ANSWER goto test_signing_chosen
set ANSWER | findstr /I /R /X /C:"ANSWER=n" /C:"ANSWER=no" >nul && set "TEST_SIGNING=keep"
:test_signing_chosen
if "%TEST_SIGNING%"=="keep" exit /b 0
rem 0 means that protection is on, and -1 that it's off. "if errorlevel" treats -1 as success.
manage-bde -status %SystemDrive% -protectionaserrorlevel >nul 2>&1 && (
    echo Test signing stays on: BitLocker would ask for its recovery key after this change. To turn it off:
    echo   manage-bde -protectors -disable %SystemDrive%
    echo   bcdedit /set testsigning off
    exit /b 0
)
bcdedit /set testsigning off >nul 2>&1 && (echo Turned off test signing.) || echo Error: could not turn off test signing.
exit /b 0
