# Volume Drivers for Windows

> [!WARNING]
> **Disclaimer:** This project is a mad and dangerous experiment!
> I wanted a way to access a LUKS encrypted disk from Windows without
> booting up a Linux kernel. So I have been doing what the kiddos did
> with that recently released triple A game: asking Claude to do it!
> And not merely asking: I put an agent in a sandbox with a VM and run it
> in an infinite loop so it can write and test drivers on its own.
>
> Everything is provided as is, with no warranty of any kind!
> It may corrupt your file system! Use at your own risk!

So far the drivers have been tested for **over 114 hours**.

* [WinLUKS](https://github.com/pinting/winluks) (`luks`) opens LUKS1 and LUKS2 containers as Windows volumes.
* [WinExt4](https://github.com/pinting/winext4) (`ext4`) reads and writes ext2, ext3 and ext4. A complete rewrite, based on Ext4Fsd.
* [WinBtrfs](https://github.com/pinting/winbtrfs) (`btrfs`) reads and writes Btrfs. Based on Mark Harmstone's WinBtrfs,
  with several parts reworked or rewritten.

**NTFS vs. LUKS + ext4 on Samsung SSD 970 EVO Plus 1TB NVMe**

![Samsung SSD 970 EVO 1TB WinLUKS and WinExt4](screenshot2.png)

**NTFS vs. LUKS + ext4 Samsung SSD 870 EVO 1TB SATA3**

![Samsung SSD 870 EVO 1TB WinLUKS and WinExt4](screenshot1.png)

## Architecture

None of this would be possible without the work of the people named first in each part.

### WinLUKS

> **Credits:** Clemens Fruhwirth, who designed LUKS; Milan Broz and the developers of
> [cryptsetup](https://gitlab.com/cryptsetup/cryptsetup); Jana Saout and the developers of
> Linux' dm-crypt.

* Creates a volume device for each open container. It is neither a filter driver nor part of
  the boot path, and Windows only loads it when a container is opened.
* The cipher is 8-way pipelined AES-NI XTS. Worker threads encrypt and send queued requests on
  several CPUs; a large write is shared out between them in 512 KiB pieces.
* It runs at `DISPATCH_LEVEL` in short chunks, so that no register holding round keys is saved
  where it can't be wiped. Closing wipes the key and every copy the driver can reach.
* Its volumes are outside the PnP volume stack, so none of Windows' volume filters (`volsnap`,
  `fvevol`) see their I/O. Flushes and write-through writes do reach the disk.

### WinExt4

> **Credits:** Matt Wu, who created [Ext2Fsd](https://github.com/matt-wu/Ext3Fsd); Bo Branten,
> who carries it on as [Ext4Fsd](https://github.com/bobranten/Ext4Fsd), which WinExt4 is a
> rewrite of; KaHo Ng (Ext2Fsd) and Grzegorz Kostka
> ([lwext4](https://github.com/gkostka/lwext4)). Rémy Card, Stephen Tweedie, Theodore Ts'o,
> Andreas Dilger and the other developers of ext2, ext3 and ext4 in Linux.

* A file system driver that works with Windows' mount manager, PnP and cache manager directly,
  without a service or helper program. ext4 partitions get a drive letter by themselves.
* Unbuffered I/O goes straight to the disk asynchronously. Writes into blocks still to be
  allocated run in worker threads, with unwritten extents.
* Inodes, directory blocks and name lookups are cached; `GetFileAttributesEx` is answered
  without opening the file.
* Metadata is journaled (jbd2) and the journal is replayed at mount. Freed clusters are TRIMmed
  once the journal can't bring them back.

### WinBtrfs

> **Credits:** Mark Harmstone, who wrote [WinBtrfs](https://github.com/maharmstone/btrfs);
> Chris Mason and the developers of Btrfs in Linux.

* Based on WinBtrfs 1.10, but no longer a fork with a few fixes: the write path, flushes, disk
  removal, RAID with failing disks, send and receive, scrub, and much of the file semantics were
  reworked or rewritten. The [README](https://github.com/pinting/winbtrfs#what-has-changed)
  tells what changed, and [FIXES.md](https://github.com/pinting/winbtrfs/blob/master/FIXES.md)
  lists the bugs fixed on the way.
* RAID0, 1, 10, 5 and 6, subvolumes, snapshots, send and receive, reflink copies, compression
  (zlib, LZO, Zstd), scrub, balance, ACLs and alternate data streams.
* Flushes and write-through writes commit before they return. USB disks set for quick removal
  commit within 100 ms of a change.
* No code comes from Linux or other GPL sources, so it stays under the LGPL v3.
* Tested like the other drivers, plus tests of Btrfs' own (`B1` to `B22`). After each test
  `btrfs check` reads the disk on the host.
* `install.bat` asks for a Linux user id and maps your Windows account and Administrators to it
  (WinBtrfs' `Mappings` and `GroupMappings`), so the files you create belong to that user, with
  permissions 644 (directories 755).

### Tests

* `make setup` installs Windows 11 unattended into a KVM virtual machine. A Go suite creates
  disks on the host, hot-plugs them into the VM, lets Windows use them and checks the results
  on the host with independent tools.
* The VM runs on a throw-away overlay of its disk in `/tmp/volume-drivers`, as does everything
  else the tests write: with a `tmpfs` there (about 24 GiB), nothing wears the host's SSD.

## Limitations

What is undecided, unexplained or not finished yet is in [OPEN-QUESTIONS.md](OPEN-QUESTIONS.md).

All drivers:

* They are test-signed: Secure Boot has to be off and test signing on (`install.bat` turns test
  signing on).
* Hibernation and Fast Startup have to be off (`powercfg /h off`): while hibernation is on,
  WinLUKS opens nothing and WinExt4 mounts read-only. Nothing overrides this.

WinLUKS:

* Containers on USB and removable disks are refused, unless it was installed with
  `install.bat --allow-removable`. Close them before unplugging the disk.
* No shadow copies (Previous Versions, VSS backups), paging files, hibernation files or crash
  dumps on its volumes.
* Only AES (XTS, CBC). It doesn't create containers or change key slots, and refuses
  dm-integrity and containers being re-encrypted.
* The key is in kernel memory while a container is open, so a crash dump can contain it.
* Disk Management shows a whole-disk container as uninitialized; initializing it destroys the
  LUKS header.
* If a disk with NTFS or exFAT is pulled out during writes, the driver may not unload before
  the next restart. Not seen with ext4.
* If a removable disk reports that its medium may have changed, the container closes unless its
  LUKS header is still there (and always with a detached header).
* The driver can't be replaced while containers are open.

WinExt4:

* Linux permissions and ACLs aren't mapped to Windows ones; only the read-only attribute follows
  the write permission.
* Encrypted files (fscrypt) can't be read; fs-verity files are read-only.
* Fast commits aren't replayed: a volume with pending ones mounts read-only until Linux or
  `e2fsck` has seen it.
* `compression`, `dirdata` and online resize aren't supported; external journals only when clean.
* Replacing or uninstalling the driver takes a restart.

WinBtrfs (see its [README](https://github.com/pinting/winbtrfs#limitations) for all of them):

* Btrfs' log tree is discarded at the mount, not replayed. If Linux crashed or lost power, what
  was saved with `fsync` since its last commit is lost: mount the volume in Linux once first.
* If a commit fails (for want of memory, or because the disk refuses writes), the volume is
  read-only until it is mounted again, as it was at the last commit.
* Locking or dismounting the volume can fail while files are open, for example while an
  antivirus scans them.
* Quotas aren't kept up to date, and there is no defragmentation. RAID on removable media isn't
  supported.
* Installing the driver takes a restart.

## Installing

Back up your disks first.

1. Build the drivers on Linux (`git clone --recursive`, then `make build`, see
   [below](#building-and-testing)) and copy `dist` to the Windows machine.
2. Turn off Secure Boot in the firmware settings, and hibernation and BitLocker (until the next
   restart) from an elevated prompt:

   ```
   powercfg /h off
   manage-bde -protectors -disable C:
   ```

3. Run `install.bat` and restart. It turns on test signing, installs all three drivers and asks
   for a Linux user id (1000 by default).

   ```
   install.bat [luks] [ext4] [btrfs] [--uid N] [--allow-removable]
   ```

   Each driver's folder has an `install.bat` of its own, too. `--allow-removable` is for
   containers on USB disks. If Defender quarantines the files, exclude them:
   `Add-MpPreference -ExclusionPath C:\opt,C:\Windows\System32\drivers`

   Only administrators may change `C:\opt\bin` and `C:\opt\winbtrfs` (programs that run as
   administrator start from them), nor rename `C:\opt`. The installers set that, and stop if they
   find a file there that an administrator didn't put there.
4. Open the container from the tray icon or an elevated prompt. Leave out `--readonly` once you
   trust the drivers.

   ```
   winluks list
   winluks open disk1p1 --readonly
   winluks close E:
   ```

New files on ext4 and Btrfs belong to that Linux user and the group with the same number. Files
get mode 644, directories 755; on Btrfs that is what they inherit from a directory with 755.

To uninstall, run `C:\opt\bin\uninstall-winluks.bat`, `C:\opt\bin\uninstall-winext4.bat` and
`C:\opt\winbtrfs\uninstall.bat` and restart, then `bcdedit /set testsigning off`.

## Building and testing

```bash
sudo apt-get install -y qemu-system-x86 qemu-utils ovmf swtpm swtpm-tools xorriso \
  gcc-mingw-w64-x86-64 g++-mingw-w64-x86-64 cmake ninja-build osslsigncode openssl \
  cryptsetup btrfs-progs ntfs-3g exfatprogs dosfstools fdisk gdisk 7zip msitools golang-go \
  clang lld libclang-rt-dev

git clone --recursive https://github.com/pinting/volume-drivers.git
```

```bash
make build      # Build the drivers into dist
make dist       # Zip them and their source code
make setup      # Install the VM (needs windows.iso)
make install    # Install the drivers in the VM
make check      # Run the host tests
make test       # Run the VM tests, e.g. TEST_FLAGS="--enc luks --fs ext4"
make test-loop  # Run all of them in the background, round after round; see STATE.txt
```

The VM has 8 GiB of RAM and 6 CPUs (`VM_MEM`, `VM_CPUS`). Its administrator is `admin`, password
`KvmTest123!`; WinRM, RDP and VNC listen on 127.0.0.1 (ports 5985, 3389, 5900).

## Licence

LGPL-2.1-or-later, see [LICENSE](LICENSE). The drivers are separate programs with their own
licences: WinLUKS LGPL-2.1-or-later, WinExt4 GPL-2.0-only, WinBtrfs LGPL-3.0-or-later.
