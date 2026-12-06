# Volume Drivers for Windows

> [!WARNING]
> **Disclaimer:** This project is a mad and dangerous experiment!
> I wanted a way to access a LUKS encrypted disk from Windows without
> booting up a Linux kernel. So I have been doing what the kiddos did
> with that recently released triple A game: asking Claude to do it!
> And not merely asking: I put an agent in a sandbox with a VM and run it
> in an infinite loop so it can write and test drivers on its own.
>
> Everything is provided as is, with no warranty!
> It may corrupt your file system! Use at your own risk!
> Not affiliated with or endorsed by any company mentioned here.
>
> **WORK IN PROGRESS!**

![Opening a LUKS2 disk containing an ext4 file system on Windows with WinLUKS and WinExt4](screenshot.png)

This repository is a collection of Windows storage drivers and a test environment.
`make setup` installs Windows 11 unattended into a KVM virtual machine and an integration
suite in Go drives it from Linux. The suite creates disks on the host, hot-plugs them into
the VM, lets Windows use them and checks the results on the host with independent tools.

It tests [WinLUKS](https://github.com/pinting/winluks) (the `luks/` submodule) and WinExt4
(the `ext4/` submodule) across combinations of encryption (`--enc none,luks`) and file
systems (`--fs none,ntfs,exfat,ext4`). [GOAL.md](GOAL.md) describes the environment and
every test.

Huge thanks to Matt Wu and KaHo Ng ([Ext2Fsd](https://github.com/matt-wu/Ext3Fsd)),
Grzegorz Kostka ([lwext4](https://github.com/gkostka/lwext4)), Bo Branten
([Ext4Fsd](https://github.com/bobranten/Ext4Fsd)), Mark Harmstone
([WinBtrfs](https://github.com/maharmstone/btrfs)) and everyone else who worked on the
Linux kernel, cryptsetup and the Btrfs file system. None of this would be possible
without their work!

## Installing the drivers on Windows

These steps install WinLUKS and WinExt4 on a real Windows 10/11 (x64) machine, for example
to open an ext4 file system inside a LUKS container. Both drivers are test-signed and
experimental, so back up your disks first.

1. Build the drivers on Linux (see [Setup](#setup) for the packages):

   ```bash
   make -C luks    # luks/dist/winluks.exe, luks/dist/winluks.sys
   make -C ext4    # ext4/dist/winext4.sys, ext4/dist/winext4.inf
   ```

   Copy the four files into one folder on the Windows machine, for example `C:\winluks`.
2. If BitLocker protects the system drive, suspend it (`manage-bde -protectors -disable C:`),
   otherwise changing the boot configuration can trigger BitLocker recovery.
3. Turn off Secure Boot in the UEFI firmware settings. Windows doesn't allow test signing
   while Secure Boot is on.
4. From an elevated prompt, turn on test signing and restart:

   ```
   bcdedit /set testsigning on
   shutdown /r /t 0
   ```

5. Turn off Fast Startup (Control Panel > Power Options > Choose what the power buttons do)
   or hibernation as a whole (`powercfg /h off`); `winluks open` refuses to run while Fast
   Startup is on.
6. Optionally exclude the folder and the installed drivers from Microsoft Defender so it
   doesn't quarantine the freshly built binaries (PowerShell):
   `Add-MpPreference -ExclusionPath C:\winluks,C:\Windows\System32\drivers\winluks.sys,C:\Windows\System32\drivers\winext4.sys`
7. Install WinExt4 from an elevated prompt, then restart:

   ```
   rundll32 setupapi.dll,InstallHinfSection DefaultInstall.NTamd64 132 C:\winluks\winext4.inf
   shutdown /r /t 0
   ```

8. Install WinLUKS from an elevated prompt (no restart needed; it prints the self-test result):

   ```
   C:\winluks\winluks.exe install C:\winluks\winluks.sys
   ```

9. Open the container. WinLUKS creates the decrypted volume and WinExt4 mounts the ext4 file
   system on it with a drive letter:

   ```
   C:\winluks\winluks.exe list
   C:\winluks\winluks.exe open disk1p1 --readonly
   C:\winluks\winluks.exe close E:
   ```

   Drop `--readonly` once you trust the drivers.

To uninstall, run `winluks close --all` and `winluks uninstall`, then
`rundll32 setupapi.dll,InstallHinfSection DefaultUninstall.NTamd64 132 C:\winluks\winext4.inf`
and restart. Afterwards turn test signing off with `bcdedit /set testsigning off`. The
[WinLUKS](luks/README.md#installing) and [WinExt4](ext4/README.md#installing) READMEs
describe each driver on its own.

## Setup

```bash
git clone --recursive git@github.com:pinting/volume-drivers.git
cd volume-drivers

sudo apt-get install -y qemu-system-x86 qemu-utils ovmf swtpm swtpm-tools xorriso \
  gcc-mingw-w64-x86-64 cmake ninja-build osslsigncode openssl cryptsetup ntfs-3g exfatprogs \
  dosfstools fdisk gdisk 7zip msitools golang-go \
  clang libclang-rt-dev

make setup
```

## Usage

```bash
make build
make check
make check FUZZ_SECONDS=1800
make test
make test TEST_FLAGS="--enc luks --fs none"          # pure encryption driver tests (no FS)
make test TEST_FLAGS="--enc none --fs ext4"          # ext4 driver without encryption
make test TEST_FLAGS="--enc luks --fs ext4"          # ext4 stacked on WinLUKS
make test TEST_FLAGS="--enc none,luks --fs none,all" # full encryption x FS matrix
make test TEST_FLAGS="--only L3,F2 --keep-going"
make test TEST_FLAGS="--enc none --fs ext4 --verifier --keep-going"
make ramdisk-on                                      # mount 10 GiB tmpfs for hot-plugged test images
make ramdisk-off                                     # unmount tmpfs (back to SSD/disk)
make start
make stop
make clean
```

### Hot-plugged test images: disk vs. RAM (`tmpfs`)

By default, tests create hot-plugged disk images on disk under `build/winluks-test/`
(override with `TEST_WORK=/path`, `WLTEST_WORK=/path` or `--work /path`). Both `make test`
and `wltest` print on startup whether the work directory is backed by RAM (`tmpfs`) or
disk.

To avoid SSD wear and speed up sync-heavy USB tests, mount a `tmpfs` RAM disk before running
tests (the Windows OS image `vm/windows.qcow2` stays on disk):

```bash
make ramdisk-on                   # mounts 10G tmpfs at build/winluks-test (override RAMDISK_SIZE=...)
make test TEST_FLAGS="--enc none --fs ext4"
make ramdisk-off                  # unmounts tmpfs when done
```

`build/wltest list` prints which tests a given selection will run. `build/wlvm ps "<command>"`
runs PowerShell in the guest. `build/wlvm` can also check the VM's state, press keys, take
screenshots and power the VM down (see `build/wlvm --help`).

The VM's administrator account is `admin` (password `KvmTest123!`). WinRM listens on
127.0.0.1:5985, RDP on 127.0.0.1:3389 and VNC on 127.0.0.1:5900.

## Licence

LGPL-2.1-or-later, see [LICENSE](LICENSE).
