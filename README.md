# Volume Drivers for Windows

> [!WARNING]
> **Disclaimer:** This project is a mad and dangerous experiment! I wanted a way to access a LUKS encrypted disk from Windows without booting up a Linux kernel. So I have been doing what the kiddos did with that recently released triple A game: asking Claude to do it! And not merely asking: I put an agent in a sandbox with a VM and run it in an infinite loop so it can write and test drivers on its own.
>
> Everything is provided as is with no warranty of any kind! It may corrupt your file system! Use at your own risk!
>
> **Under development!**

> [!NOTE]
> **Status:** So far the drivers have been tested for **over 305 hours**, they are stableish, but they are **still not recommended for daily use!**

* [WinLUKS](https://github.com/pinting/winluks) (`luks`) opens LUKS1 and LUKS2 containers as Windows volumes.
* [WinExt4](https://github.com/pinting/winext4) (`ext4`) reads and writes ext2, ext3 and ext4. A complete rewrite based on [Ext4Fsd](https://github.com/bobranten/Ext4Fsd).
* [WinBtrfsFork](https://github.com/pinting/winbtrfsfork) (`btrfs`) reads and writes Btrfs. A fork of Mark Harmstone's
  [WinBtrfs](https://github.com/maharmstone/btrfs).

## Projects

None of this would be possible without the people credited in each part.

### WinLUKS

> **Credits:** Clemens Fruhwirth, who designed LUKS. Milan Broz and the developers of
> [cryptsetup](https://gitlab.com/cryptsetup/cryptsetup). Jana Saout and the developers of
> Linux' dm-crypt.

* Creates a volume device for each open container. It isn't a filter driver and only gets loaded when a
  container is opened.
* Encrypts with AES-NI on several CPUs at once.
* Its volumes are outside the PnP volume stack. Windows' volume filters (`volsnap`, `fvevol`) don't see
  their I/O.

### WinExt4

> **Credits:** Matt Wu, who created [Ext2Fsd](https://github.com/matt-wu/Ext3Fsd). Bo Branten,
> who carries it on as [Ext4Fsd](https://github.com/bobranten/Ext4Fsd). WinExt4 is a rewrite of
> it. KaHo Ng (Ext2Fsd) and Grzegorz Kostka ([lwext4](https://github.com/gkostka/lwext4)). Rémy
> Card, Stephen Tweedie, Theodore Ts'o, Andreas Dilger and the other developers of ext2, ext3 and
> ext4 in Linux.

* Works directly with Windows' mount manager, PnP and cache manager. ext4 partitions get a drive letter
  without a service or helper program.
* Keeps what ext4 doesn't have, such as Windows' access rights and named streams, in extended
  attributes.
* Caches inodes, directory blocks and name lookups. Unbuffered I/O goes straight to the disk.

### WinBtrfsFork

> **Credits:** Mark Harmstone, who wrote [WinBtrfs](https://github.com/maharmstone/btrfs) from
> scratch and has maintained it since 2016. Without his work this driver could not exist and most
> of its code is still his. Pierre Schweitzer and the other contributors to his project. Chris
> Mason, who created Btrfs. The developers of Btrfs in Linux.

* Forked from WinBtrfs 1.10. The write path, flushes, disk removal, RAID with failing disks,
  send and receive, scrub and some file semantics
  [have been reworked](https://github.com/pinting/winbtrfsfork#what-has-changed).
* Adds a `btrfs` command like the one on Linux.
* Contains no code from Linux or other GPL sources.

### Tests

* `make setup` installs Windows 11 into a KVM virtual machine. The tests create disks on the host,
  plug them into the VM, let Windows use them and check the results on the host with independent
  tools such as `e2fsck` and `btrfs check`.
* The test disks and the VM's disk changes go to `/tmp/volume-drivers`. A `.env` file can name other
  directories (`cp .env.template .env`). With a `tmpfs` of 10 GiB there they don't wear the host's SSD.

## Limitations

These are the most important ones. The READMEs of [WinLUKS](https://github.com/pinting/winluks#limitations),
[WinExt4](https://github.com/pinting/winext4#limitations) and
[WinBtrfsFork](https://github.com/pinting/winbtrfsfork#limitations) list the rest.

* The drivers are test-signed. Windows only loads them with Secure Boot off and test signing on.
* Hibernation and Fast Startup have to be off because Linux could change a volume while Windows is off.
  Otherwise WinLUKS opens nothing and the other two mount read-only.
* USB and other removable disks are left alone unless you allow them. Pulling out a disk loses what isn't
  written yet. Close containers before unplugging their disk.
* Disk Management shows a whole-disk LUKS container as uninitialized. Initializing it destroys the
  container's header.
* After a crash of Linux an ext4 or Btrfs volume can be read-only until Linux has mounted it once.
* Files on ext4 are open to every user of the PC unless access rights were set in Windows.
* WinLUKS only supports AES.

## Performance

**NTFS vs. LUKS + ext4 vs. LUKS + btrfs on Samsung SSD 970 EVO Plus 1TB NVMe**

Measured with volume-drivers [`da69f2a`](https://github.com/pinting/volume-drivers/commit/da69f2a): WinLUKS
[`6a5f1a7`](https://github.com/pinting/winluks/commit/6a5f1a7), WinExt4
[`eecbfb0`](https://github.com/pinting/winext4/commit/eecbfb0) and WinBtrfsFork
[`7a1cae49`](https://github.com/pinting/winbtrfsfork/commit/7a1cae49).

![NTFS vs. LUKS + ext4 vs. LUKS + btrfs](screenshot.png)

## Installing

Back up your disks first.

1. [Build the drivers](#building-and-testing) on Linux and copy `dist` to the Windows machine.
2. Turn off Secure Boot in the firmware settings. Then turn off hibernation and suspend BitLocker from an
   elevated prompt:

   ```
   powercfg /h off
   manage-bde -protectors -disable C:
   ```

3. Run `install.bat` and restart. It turns on test signing and installs all three drivers.

   ```
   install.bat [luks] [ext4] [btrfs] [--uid N] [--file-mode MODE] [--dir-mode MODE]
               [--allow-removable | --no-removable]
   ```

   It asks for what the flags don't give. Enter takes the default or keeps what is already set:

   | Question | Flag | Default |
   |---|---|---|
   | Linux user and group that own the files you create | `--uid N` | 1000 |
   | Permissions of new files | `--file-mode MODE` | 644 |
   | Permissions of new folders | `--dir-mode MODE` | 755 |
   | Use USB and other removable disks | `--allow-removable`, `--no-removable` | no |

   To change an answer later, run it again with the flag and restart.

   Everything goes to `C:\opt\volume-drivers`. The three `bin` folders are added to the system `PATH`:

   ```
   C:\opt\volume-drivers\
     uninstall.bat          removes all of them
     winluks\
       bin\                 winluks.exe, winlukstray.exe
       uninstall.bat        removes only this one
     winext4\
       bin\                 mkext4.exe
       uninstall.bat
     winbtrfs\
       bin\                 btrfs.exe, mkbtrfs.exe
       uninstall.bat
   ```

   If Defender quarantines the files, exclude them:
   `Add-MpPreference -ExclusionPath C:\opt\volume-drivers,C:\Windows\System32\drivers`

4. Open the container from the tray icon or an elevated prompt. Leave out `--readonly` once you
   trust the drivers.

   ```
   winluks list
   winluks open disk1p1 --readonly
   winluks close E:
   ```

## Formatting

**Everything on the partition gets lost.** All three tools show what is on it and only start after you
type yes in uppercase. Run them from an elevated prompt. Each takes a drive (`E:`), a partition
(`disk1p1`) or a disk without partitions (`disk1`). `winluks list` shows their names.

A LUKS container with a file system in it takes one command:

```
winluks format disk1p1 --fs ext4 --label Backup
```

`--fs` can be `ext4`, `btrfs`, `ntfs`, `exfat` or `fat32`. The volume is open afterwards. Without `--fs`
you only get the empty container.

Without encryption:

```
mkext4 disk1p1 --label Backup
mkbtrfs disk1p1 --label Backup
```

Create new partitions in Disk Management without formatting them. All three refuse the Windows volume,
disks that still have partitions and volumes that are in use. The READMEs of
[WinLUKS](https://github.com/pinting/winluks#creating-containers),
[WinExt4](https://github.com/pinting/winext4#formatting) and
[WinBtrfsFork](https://github.com/pinting/winbtrfsfork#formatting) list all options.

## Uninstalling

Run `C:\opt\volume-drivers\uninstall.bat` and restart. To remove only one driver, run the `uninstall.bat`
in its folder.

## Building and testing

```bash
sudo apt-get install -y qemu-system-x86 qemu-utils ovmf wimtools mtools curl \
  gcc-mingw-w64-x86-64 g++-mingw-w64-x86-64 cmake ninja-build osslsigncode openssl \
  cryptsetup btrfs-progs ntfs-3g exfatprogs dosfstools fdisk gdisk 7zip msitools golang-go \
  clang lld libclang-rt-dev

git clone --recursive https://github.com/pinting/volume-drivers.git
```

```bash
make build      # Build the drivers into dist
make dist       # Zip them and their source code
make setup      # Make the test VM's Windows (needs windows.iso)
make start      # Boot the VM with the drivers installed
make check      # Run the host tests
make test       # Run the VM tests, e.g. TEST_FLAGS="--enc luks --fs ext4"
make test-loop  # Run all of them in the background, round after round; see build/wlqueue state
```

`make setup` writes a small Windows without a desktop, a paging file or a TPM to `vm/windows11.qcow2`.
The tests never change it. Each test starts in a few seconds in a new Windows with the drivers
installed. What that writes stays in RAM until it is thrown away (`.env` says where). If Windows
crashes, the test's result has the debugger's analysis of the dump.

The VM takes 4 GiB of RAM (6 GiB for one test) and 6 CPUs (`WLTEST_CPUS` in `.env`). `build/wlvm` runs
commands in it, see `build/wlvm --help`. VNC listens on 127.0.0.1 (port 5900). The administrator is `admin`
with the password `KvmTest123!`.

QEMU's USB disks lose requests and each one costs 21 seconds. A QEMU built with
`tests/thirdparty/qemu-usb-storage.patch` doesn't have this problem. Name it in `.env` (`WLTEST_QEMU`).

## Licence

This repository is LGPL-2.1-or-later, see [LICENSE](LICENSE). The drivers are separate programs with
their own licences:

* WinLUKS: LGPL-2.1-or-later ([LICENSE](https://github.com/pinting/winluks/blob/master/LICENSE))
* WinExt4: GPL-2.0-only ([LICENSE](https://github.com/pinting/winext4/blob/master/LICENSE))
* WinBtrfsFork: LGPL-3.0-or-later ([LICENSE](https://github.com/pinting/winbtrfsfork/blob/master/LICENSE))
