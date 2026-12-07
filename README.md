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
systems (`--fs none,ntfs,exfat,ext4`).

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
   make -C luks    # luks/dist/{winluks.sys,winluks.exe,winlukstray.exe,install.bat,uninstall.bat}
   make -C ext4    # ext4/dist/{winext4.sys,winext4.inf,install.bat,uninstall.bat}
   ```

   Copy `luks/dist/` and `ext4/dist/` onto the Windows machine.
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
6. Optionally exclude `C:\opt\bin` and the installed drivers from Microsoft Defender so it
   doesn't quarantine the freshly built binaries (PowerShell):
   `Add-MpPreference -ExclusionPath C:\opt\bin,C:\Windows\System32\drivers\winluks.sys,C:\Windows\System32\drivers\winext4.sys`
7. Run `install.bat` from the WinExt4 folder (auto-elevates via UAC; copies files to
   `C:\opt\bin`, adds it to `PATH`, and installs `winext4.inf`), then restart:

   ```
   install.bat
   shutdown /r /t 0
   ```

8. Run `install.bat` from the WinLUKS folder (auto-elevates via UAC; copies `winluks.sys`,
   `winluks.exe`, `winlukstray.exe`, and `uninstall-winluks.bat` to `C:\opt\bin`, installs
   and starts the demand-start driver, adds `C:\opt\bin` to `PATH`, registers the logon
   auto-start tray task, and starts `winlukstray.exe` — no restart needed).
9. Open the container from the WinLUKS tray icon or from an elevated prompt. WinLUKS creates
   the decrypted volume and WinExt4 mounts the ext4 file system on it with a drive letter:

   ```
   winluks list
   winluks open disk1p1 --readonly
   winluks close E:
   ```

   Drop `--readonly` once you trust the drivers.

To uninstall, close every volume (`winluks close --all`) and run
`C:\opt\bin\uninstall-winluks.bat` and `C:\opt\bin\uninstall-winext4.bat`, then restart.
Afterwards turn test signing off with `bcdedit /set testsigning off`. The
[WinLUKS](luks/README.md#installing) and [WinExt4](ext4/README.md#installing) READMEs
describe each driver on its own.

## Performance

Measured inside the Windows 11 (x64) KVM test VM (6 vCPUs with host-passthrough AES-NI &
SSE4.2, 8 GiB RAM) on identical 3 GiB virtual NVMe disks backed by Linux `tmpfs` (eliminating
host SSD variance so driver and file-system overhead is measured directly). Encrypted
configurations all use **256-bit AES-XTS** (`LUKS2 aes-xts-plain64`, 512-bit XTS key, 4096 B
sectors for WinLUKS; `XtsAes256` 100% encrypted for BitLocker); all volumes use 4 KiB blocks /
clusters.

| Workload | NTFS | NTFS + WinLUKS | ext4 (WinExt4) | ext4 + WinLUKS | NTFS + BitLocker |
| --- | ---: | ---: | ---: | ---: | ---: |
| **Large file (512 MiB, unbuffered direct I/O)** | | | | | |
| Seq Read 1 MiB (QD8) | 8,780 MB/s | 8,816 MB/s | 8,780 MB/s | 8,896 MB/s | 6,129 MB/s |
| Seq Write 1 MiB (QD8) | 2,206 MB/s | 1,792 MB/s | 2,150 MB/s | 2,449 MB/s | 1,939 MB/s |
| Rand Read 4 KiB (QD1) | 58.5 MB/s (15.0k IOPS) | 59.1 MB/s (15.1k IOPS) | 58.7 MB/s (15.0k IOPS) | 59.0 MB/s (15.1k IOPS) | 48.5 MB/s (12.4k IOPS) |
| Rand Read 4 KiB (QD32) | 77.0 MB/s (19.7k IOPS) | 76.6 MB/s (19.6k IOPS) | 74.9 MB/s (19.2k IOPS) | 75.5 MB/s (19.3k IOPS) | 70.7 MB/s (18.1k IOPS) |
| Rand Write 4 KiB (QD1) | 56.8 MB/s (14.6k IOPS) | 57.4 MB/s (14.7k IOPS) | 46.1 MB/s (11.8k IOPS) | 45.5 MB/s (11.7k IOPS) | 45.8 MB/s (11.7k IOPS) |
| Rand Write 4 KiB (QD32) | 73.4 MB/s (18.8k IOPS) | 74.0 MB/s (18.9k IOPS) | 70.0 MB/s (17.9k IOPS) | 68.5 MB/s (17.5k IOPS) | 212.7 MB/s (54.5k IOPS) |
| **Large file (512 MiB, buffered / Cache Manager)** | | | | | |
| Buffered Seq Read 1 MiB | 7,923 MB/s | 8,526 MB/s | 8,901 MB/s | 8,741 MB/s | 8,125 MB/s |
| Buffered Seq Write 1 MiB (+ flush) | 527 MB/s | 1,208 MB/s | 1,397 MB/s | 1,479 MB/s | 542 MB/s |
| **Small files (2,000 × 4 KiB)** | | | | | |
| Create + Write + Close | 7,733 files/s | 7,496 files/s | 2,042 files/s | 1,969 files/s | 7,066 files/s |
| Unbuffered Read (`NO_BUFFERING`) | 4,390 files/s | 4,409 files/s | 5,579 files/s | 5,596 files/s | 4,146 files/s |
| Delete | 10,585 files/s | 15,879 files/s | 20,456 files/s | 20,168 files/s | 11,757 files/s |

Notes:
* **WinLUKS raw block overhead (`L12`):** on a raw NVMe disk, WinLUKS reaches **92–101%** of
  unencrypted speed (8,993 MB/s seq read vs 9,095 MB/s raw; 3,051 MB/s seq write vs 3,008 MB/s
  raw) using 8-way pipelined AES-NI XTS, inline small-read decryption (`<= 64 KiB`), and an
  async fast-write slot pool.
* **NTFS + WinLUKS vs. NTFS + BitLocker:** WinLUKS matches plain NTFS on sequential reads
  (8,816 vs 8,780 MB/s, +44% over BitLocker's 6,129 MB/s) and QD1 random I/O (+22–25% over
  BitLocker); BitLocker leads on QD32 random writes via deferred write batching.
* **WinExt4:** uses asynchronous zero-relock `IoBuildPartialMdl` direct/paging I/O, hardware
  SSE4.2 CRC32C, a bounded per-directory case-insensitive 64-bit hash cache (capped at 8 MiB
  `PagedPool` per volume), an O(1) FCB hash table, and 64-bit word-skipping pending-free bitmap
  allocation. It matches NTFS on direct sequential read (~8.8–8.9 GB/s, even stacked on
  WinLUKS) and scales cleanly on QD32 random reads/writes (~75 / 70 MB/s), while beating NTFS
  on buffered sequential writes, small-file unbuffered reads, and small-file deletes (~20k
  files/s). Small-file creation (~2,000 files/s) still runs eager `fallocate` unwritten-extent
  allocation on first cached write so out-of-space errors fail `WriteFile` immediately rather
  than in the lazy writer.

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
make start
make stop
make clean
```

### Test storage layout

Occasionally changed base VM images (`windows.qcow2`, `OVMF_VARS.fd`, TPM state) live in
`vm/` and are only written during `make setup`. At runtime, `make start` and `make test` boot
`vm/windows.qcow2` read-only through a copy-on-write overlay under `/tmp/volume-drivers/vm/`
so guest `C:\` writes (`pagefile.sys`, `hiberfil.sys`, Defender, reboots) stay in RAM and
never wear the host SSD. All other frequently changing scratch data — hot-plugged test disk
images, stress-test artifacts, host unit-test images and fuzzing corpora — also defaults to
`/tmp/volume-drivers` (backed by `tmpfs` in Docker and most Linux setups; override with
`TEST_WORK=/path`, `WLTEST_WORK=/path` or `--work /path`). `wltest` prints on startup whether
the work directory is backed by RAM (`tmpfs`) or disk.

`build/wltest list` prints which tests a given selection will run. `build/wlvm ps "<command>"`
runs PowerShell in the guest. `build/wlvm` can also check the VM's state, press keys, take
screenshots and power the VM down (see `build/wlvm --help`).

The VM's administrator account is `admin` (password `KvmTest123!`). WinRM listens on
127.0.0.1:5985, RDP on 127.0.0.1:3389 and VNC on 127.0.0.1:5900.

## Licence

LGPL-2.1-or-later, see [LICENSE](LICENSE).
