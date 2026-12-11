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

5. Turn off hibernation and Fast Startup (`powercfg /h off` turns off both): while
   hibernation is on, `winluks open` refuses to run and WinExt4 mounts read-only.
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
   auto-start tray task, and starts `winlukstray.exe` — no restart needed). WinLUKS refuses
   containers on USB and removable disks unless you run `install.bat --allow-removable`.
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

Measured with `fsbench.exe` (test `P1`, median of 5 runs) inside the Windows 11 x64 KVM test
VM (6 vCPUs with host-passthrough AES-NI and SSE4.2, **4 GiB RAM**) on identical 3 GiB virtual
NVMe disks backed by the host's `tmpfs`, which takes the host SSD out of the measurement and
leaves the driver and file system overhead. The encrypted columns use **256-bit AES-XTS**
(`LUKS2 aes-xts-plain64`, 512-bit key, 4096-byte sectors for WinLUKS; `XtsAes256`, fully
encrypted, for BitLocker); all volumes use 4 KiB blocks or clusters.

| Workload | NTFS | NTFS + WinLUKS | ext4 (WinExt4) | ext4 + WinLUKS | NTFS + BitLocker |
| --- | ---: | ---: | ---: | ---: | ---: |
| **512 MiB file, unbuffered (overlapped)** | | | | | |
| Sequential write, 1 MiB, QD8 (file sized first, as CopyFile does) | 4,059 MiB/s | 3,333 MiB/s | 7,738 MiB/s | 7,159 MiB/s | 3,557 MiB/s |
| Sequential read, 1 MiB, QD8 | 10,016 MiB/s | 14,557 MiB/s | 17,753 MiB/s | 13,779 MiB/s | 5,770 MiB/s |
| Random read 4 KiB, QD1 / QD32 (IOPS) | 16.1k / 23.3k | 15.8k / 73.8k | 16.6k / 65.7k | 16.3k / 67.4k | 13.8k / 19.9k |
| Random write 4 KiB, QD1 / QD32 (IOPS) | 15.7k / 22.2k | 15.2k / 71.3k | 15.9k / 63.3k | 15.8k / 66.2k | 13.4k / 65.2k |
| **512 MiB file, buffered (Cache Manager)** | | | | | |
| Sequential write, 1 MiB (+ flush); the NTFS columns vary a lot, see below | 1,694 MiB/s | 1,454 MiB/s | 1,972 MiB/s | 1,777 MiB/s | 1,726 MiB/s |
| Sequential read, 1 MiB | 9,059 MiB/s | 9,050 MiB/s | 8,752 MiB/s | 8,753 MiB/s | 8,743 MiB/s |
| **2,000 files of 4 KiB in one directory** | | | | | |
| Create + write + close | 12,597/s | 12,711/s | 21,973/s | 22,178/s | 12,213/s |
| Enumerate (FindFirstFile, entries) | 5.07M/s | 4.98M/s | 5.13M/s | 5.13M/s | 4.85M/s |
| Stat (GetFileAttributesEx) | 280k/s | 268k/s | 318k/s | 321k/s | 282k/s |
| Open + unbuffered read + close | 5,083/s | 5,041/s | 6,603/s | 6,484/s | 4,882/s |
| Rename | 13,451/s | 13,687/s | 16,262/s | 16,534/s | 14,317/s |
| Delete | 22,779/s | 23,366/s | 41,145/s | 44,902/s | 24,111/s |

Notes:
* **Queue depth:** on this VM a single thread sending requests to the virtual NVMe disk is
  CPU-bound at about 20k IOPS (every request costs an exit to QEMU and a completion
  interrupt), which is where plain NTFS stays at QD32. WinLUKS and WinExt4 send queued
  requests down from worker threads on several CPUs, as BitLocker does for writes, and
  reach about three times as much. A large write that NTFS sends on its own (it extends a
  file one write at a time) is shared out between the WinLUKS workers in 512 KiB pieces and
  encrypted on several CPUs at once.
* **WinLUKS on a raw disk (`L12`):** sequential 1 MiB QD8 writes and reads at 110% and 143%
  of the plain disk (2,988 vs 2,697 MB/s, 13,526 vs 9,428 MB/s), random 4 KiB QD1 at 95%
  and QD32 at 277–313%. The cipher is 8-way pipelined AES-NI XTS and runs at
  `DISPATCH_LEVEL` in short chunks, so that no register holding round keys is saved where it
  can't be wiped (see the WinLUKS README).
* **WinLUKS vs. BitLocker:** ext4 + WinLUKS is ahead of NTFS + BitLocker or level with it in
  every row. NTFS + WinLUKS reads sequentially at 2.5 times BitLocker's speed, does 3.7 times
  its QD32 random reads, and is 13–15% faster at QD1; the other rows are within 10%, except
  the buffered write, whose NTFS numbers vary too much to compare (see below). It is 6% slower
  at sequential writes, and 18–36% slower there than plain NTFS. That NTFS inside WinLUKS reads
  faster than plain NTFS comes from the points above and from the volume stack, and has a
  price: a plain partition carries Windows' volume filters (`volsnap` for shadow copies,
  `fvevol` for BitLocker, which sees every I/O even on unencrypted volumes), while the
  WinLUKS volume, a device of its own outside the PnP volume stack, gets none of them, so it
  has no shadow copies (no Previous Versions, no VSS snapshots for backup tools). Crash
  safety doesn't depend on them: flushes and write-through writes reach the disk either way
  (tests `F4`, `L5`, power cuts in `F5`, `L6`).
* **WinExt4** is ahead of NTFS or level with it: unbuffered I/O goes straight to
  the disk asynchronously (writes into blocks still to allocate, as when a file is sized and
  then written by CopyFile, run in worker threads with unwritten extents),
  `GetFileAttributesEx` is answered without opening the file (`FastIoQueryOpen`), listings
  take the attributes from cached inodes under a single lock and keep recently listed
  directory blocks sorted by name hash, and inodes, directory blocks and case-insensitive
  name lookups are cached. Freed clusters are TRIMmed once the journal can't bring them back.
* **Buffered sequential writes** on NTFS depend on the state of the guest's memory and of the
  host's `tmpfs` more than on the drivers: single runs on one day gave 380–3,090 MiB/s for
  plain NTFS and 400–2,470 MiB/s for NTFS + WinLUKS. ext4 stays within 1,610–2,040 MiB/s, with
  or without WinLUKS. The other rows repeat within about 10%.

### Against plain NTFS in the same VM state (`P2`)

P1's columns are measured one after the other, and the buffered rows move with the state of
the guest's memory between them more than the drivers differ. `P2` alternates `fsbench` between
the volume under test and plain NTFS on an identical disk, in the same VM, six rounds with the
order swapped every round, and compares the medians (1.00: as fast as plain NTFS):

| Workload | NTFS + WinLUKS | ext4 (WinExt4) | ext4 + WinLUKS |
| --- | ---: | ---: | ---: |
| Sequential write, unbuffered 1 MiB QD8 | 0.64 | 1.47 | 1.31 |
| Sequential read, unbuffered 1 MiB QD8 | 1.48 | 1.66 | 1.52 |
| Random read 4 KiB QD1 | 1.00 | 1.02 | 1.00 |
| Random read 4 KiB QD32 | 3.29 | 3.10 | 3.08 |
| Random write 4 KiB QD1 | 0.99 | 1.00 | 0.98 |
| Random write 4 KiB QD32 | 3.27 | 3.11 | 3.18 |
| Buffered sequential write (+ flush); NTFS + WinLUKS over 26 rounds | 0.26 | 1.20 | 1.04 |
| Buffered sequential read | 0.99 | 0.99 | 1.00 |
| Small files: create | 1.04 | 1.74 | 1.78 |
| Small files: enumerate | 0.97 | 1.02 | 1.03 |
| Small files: stat | 0.95 | 1.12 | 1.15 |
| Small files: open + read + close | 0.99 | 1.27 | 1.24 |
| Small files: rename | 0.97 | 1.16 | 1.15 |
| Small files: delete | 0.98 | 1.89 | 1.86 |

ext4 is nowhere below 0.98, encrypted or not. NTFS + WinLUKS is within 5% of plain NTFS or
ahead, except for sequential writes: unbuffered (3,274 against 5,126 MiB/s) and buffered. The
buffered ones swing too much from run to run for six rounds to tell (sets of them came out
anywhere from 0.14 to 1.90), so that number is from 26 rounds: a median of 734 MiB/s
against 2,781 MiB/s for plain NTFS.

### On VMware

`fsbench.exe` in a Windows VM on VMware (median of 3 runs):

| Workload | ext4 + WinLUKS | NTFS |
| --- | ---: | ---: |
| **512 MiB file, unbuffered (overlapped)** | | |
| Sequential write, 1 MiB, QD8 | 1,157 MiB/s | 751 MiB/s |
| Sequential read, 1 MiB, QD8 | 7,867 MiB/s | 11,268 MiB/s |
| Random read 4 KiB, QD1 / QD32 (IOPS) | 11.7k / 81.9k | 12.1k / 40.1k |
| Random write 4 KiB, QD1 / QD32 (IOPS) | 10.1k / 68.3k | 11.2k / 38.3k |
| **512 MiB file, buffered (Cache Manager)** | | |
| Sequential write, 1 MiB (+ flush) | 804 MiB/s | 700 MiB/s |
| Sequential read, 1 MiB | 8,231 MiB/s | 7,920 MiB/s |
| **2,000 files of 4 KiB in one directory** | | |
| Create + write + close | 21,307/s | 5,807/s |
| Enumerate (FindFirstFile, entries) | 3.17M/s | 4.44M/s |
| Stat (GetFileAttributesEx) | 224k/s | 108k/s |
| Open + unbuffered read + close | 4,782/s | 3,446/s |
| Rename | 18,771/s | 7,453/s |
| Delete | 34,045/s | 12,840/s |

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
| Guest `C:` overlay (copy-on-write) | `/tmp/volume-drivers/vm/` | ~0.4 GiB after boot and deploy; 3.1–3.5 GiB after a full matrix run on a fresh overlay (earlier runs saw 1.4–2.2 GiB) (it grows with what Windows writes to `C:`: paging file, Defender definitions) |
| Test disk images and scratch, per test | `/tmp/volume-drivers/t/<test>/` | removed when the test passes, kept when it fails (the oldest failures are pruned past 6 GiB); the largest peak is 3.5–8.9 GiB (`F5`, the power-cut test's sparse 4 GiB volume plus its reference copy; TRIM of freed clusters punches holes in the images and keeps it lower), then ~4.6 GiB (`F12`, a RAM dump of the 4 GiB guest besides its volumes); LUKS images stay sparse (only what holds data is encrypted, so the 3 TiB volume of `F13` takes ~150 MiB) |
| Shared inputs (ext4 source trees) | `/tmp/volume-drivers/shared/` | ~100 MiB, wiped at the start of a run |
| Host unit-test images and fuzz corpora (`make check`) | `/tmp/volume-drivers/host_tests`, `/tmp/volume-drivers/fuzz` | ~610 MiB and ~230 MiB (the fuzz corpora grow a little with each run) |

Base image apart (it stays on the SSD and is only read), the worst case in `/tmp` is about
3.5 + 8.9 + 0.1 + 0.8 ≈ 13 GiB, so a full `make test` run stays well inside a 24 GiB `tmpfs`: every test prints its own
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

How little the VM can do with, measured on the I/O-heaviest tests (`P1`, `F2`, `F4`, `F5`, `F9`,
`F12`, `E9`, `L3`, `L4`, `L6`, `L12`; guest memory sampled every 30 s): the idle guest commits
~1.55 GiB, and under load at most ~1.75 GiB.

| `VM_MEM` | QEMU on the host | Tests | Benchmarks |
| --- | ---: | --- | --- |
| 4G (default) | ~4.1 GiB | all pass (full matrix) | the table above |
| 3G | ~3.1 GiB | all of these pass, and the first 45 of the full matrix | as at 4 GiB |
| 2G | ~2.1 GiB | all of these pass (free memory falls to ~0.2 GiB) | buffered reads and writes about halve (NTFS 3.8 GB/s read, 246 MiB/s write) and NTFS+LUKS sequential writes lose ~40%: Windows' file cache is squeezed |

So 3 GiB is the least that keeps the benchmarks honest, and 2 GiB is enough for correctness
testing; `F12`'s RAM dump in `/tmp` shrinks with the guest (~3.6 GiB peak at 3 GiB).

`build/wltest list` prints which tests a given selection will run. `build/wlvm ps "<command>"`
runs PowerShell in the guest. `build/wlvm` can also check the VM's state, press keys, take
screenshots and power the VM down (see `build/wlvm --help`).

The VM's administrator account is `admin` (password `KvmTest123!`). WinRM listens on
127.0.0.1:5985, RDP on 127.0.0.1:3389 and VNC on 127.0.0.1:5900.

## Licence

LGPL-2.1-or-later, see [LICENSE](LICENSE).
