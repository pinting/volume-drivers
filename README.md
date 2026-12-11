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

Windows drivers for Linux disks, and the test suite that checks them:

* [WinLUKS](luks/README.md) (`luks/`) opens LUKS1 and LUKS2 containers as Windows volumes.
* [WinExt4](ext4/README.md) (`ext4/`) reads and writes ext2, ext3 and ext4.

## Architecture

```
 applications
      │
 NTFS, exFAT, FAT (Windows) or WinExt4     file system
      │
 WinLUKS                                   decrypted volume (optional)
      │
 disk or partition
```

**WinLUKS**

* Creates a volume device for each open container. It is neither a filter driver nor part of
  the boot path, and Windows only loads it when a container is opened.
* The cipher is 8-way pipelined AES-NI XTS. Worker threads encrypt and send queued requests on
  several CPUs; a large write is shared out between them in 512 KiB pieces.
* It runs at `DISPATCH_LEVEL` in short chunks, so that no register holding round keys is saved
  where it can't be wiped. Closing wipes the key and every copy the driver can reach.
* Its volumes are outside the PnP volume stack, so none of Windows' volume filters (`volsnap`,
  `fvevol`) see their I/O. Flushes and write-through writes do reach the disk.

**WinExt4**

* A file system driver that works with Windows' mount manager, PnP and cache manager directly,
  without a service or helper program. ext4 partitions get a drive letter by themselves.
* Unbuffered I/O goes straight to the disk asynchronously. Writes into blocks still to be
  allocated run in worker threads, with unwritten extents.
* Inodes, directory blocks and name lookups are cached; `GetFileAttributesEx` is answered
  without opening the file.
* Metadata is journaled (jbd2) and the journal is replayed at mount. Freed clusters are TRIMmed
  once the journal can't bring them back.

**Tests**

* `make setup` installs Windows 11 unattended into a KVM virtual machine. A Go suite creates
  disks on the host, hot-plugs them into the VM, lets Windows use them and checks the results
  on the host with independent tools.
* The VM runs on a throw-away overlay of its disk in `/tmp/volume-drivers`, as does everything
  else the tests write: with a `tmpfs` there (about 24 GiB), nothing wears the host's SSD.

## Limitations

Both drivers:

* They are test-signed: Secure Boot has to be off and test signing on.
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

## Performance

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

## Installing

Back up your disks first.

1. Build the drivers on Linux (`make -C luks; make -C ext4`) and copy `luks/dist/` and
   `ext4/dist/` to the Windows machine.
2. Suspend BitLocker if it protects the system drive (`manage-bde -protectors -disable C:`),
   and turn off Secure Boot in the firmware settings.
3. From an elevated prompt, turn on test signing, turn off hibernation and restart:

   ```
   bcdedit /set testsigning on
   powercfg /h off
   shutdown /r /t 0
   ```

4. Run `install.bat` from the WinExt4 folder and restart, then `install.bat` from the WinLUKS
   folder (with `--allow-removable` for USB disks). If Defender quarantines the files:
   `Add-MpPreference -ExclusionPath C:\opt\bin,C:\Windows\System32\drivers\winluks.sys,C:\Windows\System32\drivers\winext4.sys`
5. Open the container from the tray icon or an elevated prompt. Leave out `--readonly` once you
   trust the drivers.

   ```
   winluks list
   winluks open disk1p1 --readonly
   winluks close E:
   ```

To uninstall, run `C:\opt\bin\uninstall-winluks.bat` and `C:\opt\bin\uninstall-winext4.bat`
and restart, then `bcdedit /set testsigning off`.

## Testing

```bash
git clone --recursive git@github.com:pinting/volume-drivers.git
cd volume-drivers

sudo apt-get install -y qemu-system-x86 qemu-utils ovmf swtpm swtpm-tools xorriso \
  gcc-mingw-w64-x86-64 cmake ninja-build osslsigncode openssl cryptsetup ntfs-3g exfatprogs \
  dosfstools fdisk gdisk 7zip msitools golang-go \
  clang libclang-rt-dev

make setup                                     # installs the VM (needs windows.iso)
```

```bash
make build
make check                                            # host tests and fuzzing
make test TEST_FLAGS="--enc none,luks --fs none,all"  # everything, in the VM
make test TEST_FLAGS="--enc luks --fs ext4"           # ext4 on WinLUKS
make test TEST_FLAGS="--only L3,F2 --verifier"        # some tests, under Driver Verifier
make start                                            # the VM; also: stop, reset (throws its overlay away)
```

The VM has 8 GiB of RAM and 6 CPUs (`VM_MEM`, `VM_CPUS`). Its administrator is `admin`, password
`KvmTest123!`; WinRM, RDP and VNC listen on 127.0.0.1 (ports 5985, 3389, 5900).

## Credits

Huge thanks to Matt Wu and KaHo Ng ([Ext2Fsd](https://github.com/matt-wu/Ext3Fsd)),
Grzegorz Kostka ([lwext4](https://github.com/gkostka/lwext4)), Bo Branten
([Ext4Fsd](https://github.com/bobranten/Ext4Fsd)), Mark Harmstone
([WinBtrfs](https://github.com/maharmstone/btrfs)) and everyone else who worked on the
Linux kernel, cryptsetup and the Btrfs file system. None of this would be possible
without their work!

## Licence

LGPL-2.1-or-later, see [LICENSE](LICENSE).
