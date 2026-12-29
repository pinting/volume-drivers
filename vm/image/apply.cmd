@echo off
rem SPDX-License-Identifier: LGPL-2.1-or-later
rem Copyright (C) 2026 Denes Tornyi
rem
rem Runs in Windows PE instead of startnet.cmd (wlvm image puts it there), and then powers off. If the disk is
rem empty it copies Windows from the DVD to it. This doesn't use Setup, so there are no questions, no TPM, no
rem Secure Boot and no recovery partition. If Windows is already there it makes those changes that are easier
rem while Windows isn't running.
setlocal EnableExtensions
wpeinit
set "HERE=X:\image"
set "LOG=X:\image\apply.log"
call :main >"%LOG%" 2>&1
set "RC=%errorlevel%"
echo ---- apply.cmd ended with %RC% >>"%LOG%"
type "%LOG%"
rem there is no COM1 in Windows PE, so the log goes to the USB stick from which it was booted
for %%D in (C D E F G H) do if exist %%D:\wlvm.txt copy /y "%LOG%" %%D:\apply.log >nul
if exist W:\Windows copy /y "%LOG%" W:\Windows\Panther\apply.log >nul
rem on failure keep the output on the screen for a while, for a screenshot
if not "%RC%"=="0" ping -n 60 127.0.0.1 >nul
wpeutil shutdown
exit /b

:main
diskpart /s %HERE%\letters.txt
if exist W:\Windows goto change

set "WIM="
for %%D in (C D E F G H) do if exist %%D:\sources\install.wim set "WIM=%%D:\sources\install.wim"
if not defined WIM echo no install.wim & exit /b 1
diskpart /s %HERE%\disk.txt || exit /b 2
dism /Quiet /Apply-Image /ImageFile:%WIM% /Index:1 /ApplyDir:W:\ || exit /b 3
bcdboot W:\Windows /s S: /f UEFI || exit /b 4
exit /b 0

:change
set "BCD=bcdedit /store S:\EFI\Microsoft\Boot\BCD"
%BCD% /set {default} testsigning on || exit /b 5
rem the tests cause power cuts and crashes, so always boot without offering repairs or waiting
%BCD% /set {default} recoveryenabled no || exit /b 5
%BCD% /set {default} bootstatuspolicy ignoreallfailures || exit /b 5
%BCD% /set {default} hypervisorlaunchtype off || exit /b 5
%BCD% /set {bootmgr} timeout 0 || exit /b 5
if exist W:\Windows\System32\Recovery\Winre.wim del /f /a W:\Windows\System32\Recovery\Winre.wim

if not exist W:\Windows\Panther mkdir W:\Windows\Panther
copy /y %HERE%\unattend.xml W:\Windows\Panther\unattend.xml || exit /b 6
if not exist W:\wl mkdir W:\wl
copy /y %HERE%\wlagent.exe W:\wl\wlagent.exe || exit /b 6

reg load HKLM\S W:\Windows\System32\config\SYSTEM || exit /b 7
reg load HKLM\W W:\Windows\System32\config\SOFTWARE || exit /b 7
call :registry
set "RC=%errorlevel%"
reg unload HKLM\S || exit /b 8
reg unload HKLM\W || exit /b 8
exit /b %RC%

:registry
reg import %HERE%\offline.reg || exit /b 9
rem don't create services that don't exist in this version of Windows
for /f "usebackq eol=# tokens=1" %%S in ("%HERE%\services-off.txt") do (
    reg query HKLM\S\ControlSet001\Services\%%S >nul 2>&1 && (
        reg add HKLM\S\ControlSet001\Services\%%S /v Start /t REG_DWORD /d 4 /f >nul || exit /b 10
    ) || echo no service %%S
)
exit /b 0
