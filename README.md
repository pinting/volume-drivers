# Volume Drivers for Windows

> [!WARNING]
> **Disclaimer:** This project is a mad and dangerous experiment! I wanted a way to access a LUKS encrypted disk from Windows without booting up a Linux kernel. So I have been doing what the kiddos did with that recently released triple A game: asking Claude to do it! And not merely asking: I put an agent in a sandbox with a VM and run it in an infinite loop so it can write and test drivers on its own.
>
> Everything is provided as is with no warranty of any kind! It may corrupt your file system! Use at your own risk!
>
> **Under development!**

> [!NOTE]
> **Status:** So far the drivers have been tested for **over 250 hours**, but they are **still not ready for daily use!**
>
> I have been using a WinLUKS + WinExt4 build from `36b25ec` since 2026-12-22 on my physical machine to share my Steam library between Linux and Windows, no data loss so far. Although the drivers are steadily progressing towards stability, since `fe40f04` they have become unstable again due to feature requests (especially WinBtrfsFork)!

* [WinLUKS](https://github.com/pinting/winluks) (`luks`) opens LUKS1 and LUKS2 containers as Windows volumes.
* [WinExt4](https://github.com/pinting/winext4) (`ext4`) reads and writes ext2, ext3 and ext4. A complete rewrite based on [Ext4Fsd](https://github.com/bobranten/Ext4Fsd).
* [WinBtrfsFork](https://github.com/pinting/winbtrfsfork) (`btrfs`) reads and writes Btrfs. A fork of Mark Harmstone's
  [WinBtrfs](https://github.com/maharmstone/btrfs).

**NTFS vs. LUKS + ext4 on Samsung SSD 970 EVO Plus 1TB NVMe**

![Samsung SSD 970 EVO 1TB WinLUKS and WinExt4](screenshot2.png)

**NTFS vs. LUKS + ext4 Samsung SSD 870 EVO 1TB SATA3**

![Samsung SSD 870 EVO 1TB WinLUKS and WinExt4](screenshot1.png)

## Architecture

None of this would be possible without the people credited in each part.

### WinLUKS

> **Credits:** Clemens Fruhwirth, who designed LUKS. Milan Broz and the developers of
> [cryptsetup](https://gitlab.com/cryptsetup/cryptsetup). Jana Saout and the developers of
> Linux' dm-crypt.

* Creates a volume device for each open container. Windows only loads the driver when a container
  is opened. It isn't a filter driver and has no part in booting.
* Encrypts with AES-NI on several CPUs at once.
* Keeps the round keys where they can be wiped. Closing a container wipes every copy of the key
  the driver can reach.
* Its volumes are outside the PnP volume stack: Windows' volume filters (`volsnap`, `fvevol`) don't
  see their I/O. Flushes and write-through writes still reach the disk.

### WinExt4

> **Credits:** Matt Wu, who created [Ext2Fsd](https://github.com/matt-wu/Ext3Fsd). Bo Branten,
> who carries it on as [Ext4Fsd](https://github.com/bobranten/Ext4Fsd). WinExt4 is a rewrite of
> it. KaHo Ng (Ext2Fsd) and Grzegorz Kostka ([lwext4](https://github.com/gkostka/lwext4)). Rémy
> Card, Stephen Tweedie, Theodore Ts'o, Andreas Dilger and the other developers of ext2, ext3 and
> ext4 in Linux.

* Works directly with Windows' mount manager, PnP and cache manager. It needs no service or helper
  program and ext4 partitions get a drive letter by themselves.
* Sends unbuffered I/O straight to the disk.
* Caches inodes, directory blocks and name lookups.
* Keeps Windows' attributes, access rights, named streams, object IDs and reparse points such as
  junctions in extended attributes, most of them where Samba keeps them.
* Journals metadata (jbd2) and replays the journal at mount. Freed space is TRIMmed once the
  journal can't bring it back.

### WinBtrfsFork

> **Credits:** Mark Harmstone, who wrote [WinBtrfs](https://github.com/maharmstone/btrfs) from
> scratch and has maintained it since 2016. Without his work this driver could not exist and most
> of its code is still his. Pierre Schweitzer and the other contributors to his project. Chris
> Mason, who created Btrfs. The developers of Btrfs in Linux.

* Forked from WinBtrfs 1.10. The write path, flushes, disk removal, RAID with failing disks,
  send and receive, scrub and some file semantics have been reworked.
* Supports RAID0, 1, 10, 5 and 6, subvolumes, snapshots, send and receive, reflink copies,
  compression, scrub, balance, ACLs and alternate data streams.
* Comes with a `btrfs` command that is used like the one on Linux.
* Contains no code from Linux or other GPL sources and stays under the LGPL v3.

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

All drivers:

* They are test-signed. Secure Boot has to be off and test signing on (`install.bat` turns it on).
* USB and other removable disks are left alone unless you allow them with `--allow-removable`. If such
  a disk is pulled out, what isn't written yet is lost.
* Hibernation and Fast Startup have to be off (`powercfg /h off`). While hibernation is on, WinLUKS
  opens nothing. WinExt4 and WinBtrfsFork mount read-only because Linux could change a volume while
  Windows is off. Volumes that are already open are closed before Windows sleeps, hibernates or shuts
  down.
* Replacing WinExt4 or WinBtrfsFork takes a restart. WinLUKS can't be replaced while containers are
  open.

WinLUKS:

* Close containers on USB disks before unplugging the disk.
* Disk Management shows a whole-disk container as uninitialized. Initializing it destroys the LUKS
  header.
* The key is in kernel memory while a container is open. A crash dump can contain it.
* It only supports AES. Change passphrases and key slots with cryptsetup.
* Detached headers have to be backups of the container's own header.
* Its volumes can't hold shadow copies, paging files, hibernation files or crash dumps.

WinExt4:

* Windows and Linux don't see each other's access rights. Files without rights set in Windows are open
  to every user of the PC.
* A file's streams, access rights and other attributes share about 4 KB unless the volume has `ea_inode`.
* A volume with pending fast commits mounts read-only until Linux or `e2fsck` has seen it.
* Encrypted files (fscrypt) can't be read.

WinBtrfsFork:

* If Linux crashed and left a log tree with renames or deletions on the volume, it mounts read-only
  until Linux has mounted it once.
* If a commit fails, the volume is read-only until it is mounted again.
* Defragmentation isn't implemented. Quotas aren't kept up to date.
* RAID on removable disks also needs partitions of a Linux type.

## Installing

Back up your disks first.

1. [Build the drivers](#building-and-testing) on Linux and copy `dist` to the Windows machine.
2. Turn off Secure Boot in the firmware settings. Turn off hibernation and suspend BitLocker from an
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

   If Defender quarantines the files, exclude them:
   `Add-MpPreference -ExclusionPath C:\opt,C:\Windows\System32\drivers`

   The installers let only administrators change `C:\opt\bin` and stop if they find a file there
   that an administrator didn't put there.
4. Open the container from the tray icon or an elevated prompt. Leave out `--readonly` once you
   trust the drivers.

   ```
   winluks list
   winluks open disk1p1 --readonly
   winluks close E:
   ```

## Formatting

The installers put the format tools into `C:\opt\bin` and `C:\Windows\System32`. Run them from an
elevated prompt. `winluks list` shows the names of the disks and partitions. **Everything on the
partition gets lost.** All three show what is on it and only start after you type `YES`. Scripts can
skip the question with `--yes` (`/yes` for `mkbtrfs`).

A LUKS container with a file system in it takes one command:

```
winluks format disk1p1 --fs ext4 --label Backup
```

`--fs` can be `ext4`, `btrfs`, `ntfs`, `exfat` or `fat32`. The volume is open afterwards and has a drive
letter. Without `--fs` you only get the empty container.

Without encryption:

```
mkext4 disk1p1 --label Backup
mkbtrfs E: Backup
```

Linux opens all of these. To make room for a new partition, use Disk Management and don't format the
partition there. `winluks` and `mkext4` don't touch the Windows volume, disks that still have partitions
and volumes that are in use. `mkbtrfs` only warns you if files on the volume are open. The READMEs of
[WinLUKS](https://github.com/pinting/winluks#creating-containers),
[WinExt4](https://github.com/pinting/winext4#formatting) and
[WinBtrfsFork](https://github.com/pinting/winbtrfsfork#formatting) list all options.

## Uninstalling

Run `uninstall-winluks.bat`, `uninstall-winext4.bat` and `uninstall-winbtrfs.bat` in
`C:\opt\bin` and restart. Then turn test signing off with `bcdedit /set testsigning off`.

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

The VM takes 4 GiB of RAM (6 GiB for one test) and 6 CPUs (`WLTEST_CPUS` in `.env`). QEMU's USB disks
lose requests, each costs 21 seconds: build it with `tests/thirdparty/qemu-usb-storage.patch` and name
it in `.env` (`WLTEST_QEMU`). `build/wlvm` runs commands in the VM, see `build/wlvm --help`. VNC listens on 127.0.0.1 (port 5900). The administrator
is `admin` with the password `KvmTest123!`.

## Licence

This repository is LGPL-2.1-or-later, see [LICENSE](LICENSE). The drivers are separate programs with
their own licences:

* WinLUKS: LGPL-2.1-or-later ([LICENSE](https://github.com/pinting/winluks/blob/master/LICENSE))
* WinExt4: GPL-2.0-only ([LICENSE](https://github.com/pinting/winext4/blob/master/LICENSE))
* WinBtrfsFork: LGPL-3.0-or-later ([LICENSE](https://github.com/pinting/winbtrfsfork/blob/master/LICENSE))
