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

Measured with `fsbench.exe` (test `P1`, median of 3 runs) inside the Windows 11 x64 KVM test
VM (6 vCPUs with host-passthrough AES-NI and SSE4.2, **4 GiB RAM**) on identical 3 GiB virtual
NVMe disks backed by the host's `tmpfs`, which takes the host SSD out of the measurement and
leaves the driver and file system overhead. The encrypted columns use **256-bit AES-XTS**
(`LUKS2 aes-xts-plain64`, 512-bit key, 4096-byte sectors for WinLUKS; `XtsAes256`, fully
encrypted, for BitLocker); all volumes use 4 KiB blocks or clusters.

| Workload | NTFS | NTFS + WinLUKS | ext4 (WinExt4) | ext4 + WinLUKS | NTFS + BitLocker |
| --- | ---: | ---: | ---: | ---: | ---: |
| **512 MiB file, unbuffered (overlapped)** | | | | | |
| Sequential write, 1 MiB, QD8 (file sized first, as CopyFile does) | 2,125 MiB/s | 2,389 MiB/s | 2,793 MiB/s | 2,708 MiB/s | 1,951 MiB/s |
| Sequential read, 1 MiB, QD8 | 9,013 MiB/s | 9,177 MiB/s | 9,049 MiB/s | 9,268 MiB/s | 4,998 MiB/s |
| Random read 4 KiB, QD1 / QD32 (IOPS) | 15.4k / 20.5k | 15.1k / 20.3k | 15.6k / 20.8k | 15.7k / 20.9k | 13.1k / 17.8k |
| Random write 4 KiB, QD1 / QD32 (IOPS) | 15.0k / 19.5k | 14.9k / 19.4k | 15.2k / 20.0k | 14.9k / 19.6k | 12.6k / 61.9k |
| **512 MiB file, buffered (Cache Manager)** | | | | | |
| Sequential write, 1 MiB (+ flush) | 731 MiB/s | 733 MiB/s | 1,785 MiB/s | 1,398 MiB/s | 448 MiB/s |
| Sequential read, 1 MiB | 9,378 MiB/s | 8,813 MiB/s | 8,478 MiB/s | 8,554 MiB/s | 9,138 MiB/s |
| **2,000 files of 4 KiB in one directory** | | | | | |
| Create + write + close | 10,266/s | 10,677/s | 21,232/s | 21,115/s | 10,001/s |
| Enumerate (FindFirstFile, entries) | 4.44M/s | 4.35M/s | 3.87M/s | 3.80M/s | 4.28M/s |
| Stat (GetFileAttributesEx) | 255k/s | 241k/s | 288k/s | 285k/s | 250k/s |
| Open + unbuffered read + close | 4,667/s | 4,655/s | 6,101/s | 6,099/s | 4,212/s |
| Rename | 10,849/s | 11,561/s | 15,014/s | 15,149/s | 11,513/s |
| Delete | 19,122/s | 19,566/s | 40,261/s | 40,340/s | 20,340/s |

Notes:
* **WinLUKS on a raw disk (`L12`):** sequential 1 MiB QD8 writes and reads run at 102% and
  101% of the plain disk (2,747 vs 2,687 MB/s, 9,173 vs 9,042 MB/s); random 4 KiB I/O at
  87–94%. The cipher is 8-way pipelined AES-NI XTS and runs at `DISPATCH_LEVEL` in short
  chunks, so that no register holding round keys is saved where it can't be wiped (see the
  WinLUKS README).
* **WinLUKS vs. BitLocker:** WinLUKS keeps up with plain NTFS everywhere, which puts it over 80%
  ahead of BitLocker on sequential reads and 15–19% on 4 KiB QD1 I/O. BitLocker's QD32
  random writes are three times faster (it batches them), the one row where it leads.
  That NTFS inside WinLUKS writes sequentially a little faster than plain NTFS (4–12% in
  every run) comes from the volume stack, not from the cipher, and has a price: a plain
  partition carries Windows' volume filters (`volsnap` for shadow copies, `fvevol` for
  BitLocker, which sees every I/O even on unencrypted volumes), while the WinLUKS volume, a
  device of its own outside the PnP volume stack, gets none of them, so it has no shadow
  copies (no Previous Versions, no VSS snapshots for backup tools). Crash safety doesn't
  depend on them: flushes and write-through writes reach the disk either way (tests `F4`,
  `L5`, power cuts in `F5`, `L6`). Other rows where one or the other leads swap places from
  run to run.
* **WinExt4** is ahead of NTFS or within run-to-run noise of it (the buffered sequential
  rows move by up to 40% between runs, for NTFS as much as for ext4) everywhere but directory
  enumeration, where it reaches 87%: unbuffered I/O goes straight to the disk asynchronously
  (writes into blocks still to allocate, as when a file is sized and then written by
  CopyFile, run in worker threads with unwritten extents), `GetFileAttributesEx` is
  answered without opening the file (`FastIoQueryOpen`), listings take the attributes from
  cached inodes under a single lock, and inodes, directory blocks and case-insensitive name
  lookups are cached. NTFS keeps a copy of the attributes in the directory index; ext4 sorts
  every directory block by name hash as it lists it, the remaining difference (0.26 vs.
  0.23 µs an entry).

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

### Resources: disk, tmpfs and RAM

| What | Where | Size |
| --- | --- | --- |
| Base image (`windows.qcow2`, read-only at runtime) | `vm/` on the SSD | 29.1 GiB allocated (64 GiB virtual), plus 0.5 MiB OVMF vars and the TPM state |
| Guest `C:` overlay (copy-on-write) | `/tmp/volume-drivers/vm/` | ~0.4 GiB after boot and deploy; ~1.4 GiB after a full matrix run and ~2 GiB after a day of runs (it grows with what Windows writes to `C:`: paging file, Defender definitions) |
| Test disk images and scratch, per test | `/tmp/volume-drivers/t/<test>/` | removed when the test passes, kept when it fails (the oldest failures are pruned past 6 GiB); the largest peak is ~6.7 GiB (`F5`, the power-cut test's sparse 4 GiB volume plus its reference copy), then ~4.6 GiB (`F12`, a RAM dump of the 4 GiB guest besides its volumes); LUKS images stay sparse (only what holds data is encrypted, so the 3 TiB volume of `F13` takes ~150 MiB) |
| Shared inputs (ext4 source trees) | `/tmp/volume-drivers/shared/` | ~100 MiB, wiped at the start of a run |
| Host unit-test images and fuzz corpora (`make check`) | `/tmp/volume-drivers/host_tests`, `/tmp/volume-drivers/fuzz` | ~610 MiB and ~230 MiB (the fuzz corpora grow a little with each run) |

Base image apart (it stays on the SSD and is only read), the worst case in `/tmp` is about
2 + 6.7 + 0.1 + 0.8 ≈ 9.6 GiB, so a full `make test` run stays well inside a 24 GiB `tmpfs`: every test prints its own
peak and the free space left (`work peak 426 MiB, 22.8 GiB free`), and the summary repeats
them. The overlay keeps everything the guest writes until it is thrown away: `make reset`
stops the VM and deletes it (the next start makes a new one from the base image). The harness
turns Windows Update off in each new overlay (it would download over a gigabyte into RAM
after every boot) and passes `C:` TRIM through to the overlay, but qcow2 frees space only in
whole 64 KiB clusters, so the overlay grows slowly over long runs.

The VM gets **4 GiB of RAM** and 6 vCPUs by default (`VM_MEM`, `VM_CPUS`); QEMU's resident
size is then ~4.1 GiB on the host. 4 GiB covers every test except the Argon2id key slot at
LUKS2's maximum memory cost (4 GiB): `L2` leaves that slot out unless the guest has more
memory (`make test VM_MEM=6G TEST_FLAGS="--only L2"`, after `make stop`).

`build/wltest list` prints which tests a given selection will run. `build/wlvm ps "<command>"`
runs PowerShell in the guest. `build/wlvm` can also check the VM's state, press keys, take
screenshots and power the VM down (see `build/wlvm --help`).

The VM's administrator account is `admin` (password `KvmTest123!`). WinRM listens on
127.0.0.1:5985, RDP on 127.0.0.1:3389 and VNC on 127.0.0.1:5900.

## Licence

LGPL-2.1-or-later, see [LICENSE](LICENSE).
