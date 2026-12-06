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

This repository is a collection of Windows storage drivers and a test environment. `make setup` installs Windows 11
unattended into a KVM virtual machine and an integration suite in Go drives it from
Linux. The suite creates disks on the host, hot-plugs them into the VM, lets Windows use
them and checks the results on the host with independent tools.

It tests [WinLUKS](https://github.com/pinting/winluks) (the `luks/` submodule) and WinExt4
(the `ext4/` submodule) across an orthogonal matrix of encryption layers (`--enc none,luks`)
and file systems (`--fs none,ntfs,exfat,ext4`). [GOAL.md](GOAL.md) describes the environment
and every test.

Huge thanks to Matt Wu and KaHo Ng ([Ext2Fsd](https://github.com/matt-wu/Ext3Fsd)),
Grzegorz Kostka ([lwext4](https://github.com/gkostka/lwext4)), Bo Branten
([Ext4Fsd](https://github.com/bobranten/Ext4Fsd)), Mark Harmstone
([WinBtrfs](https://github.com/maharmstone/btrfs)) and everyone else who worked on the
Linux kernel, cryptsetup and the Btrfs file system. None of this would be possible
without their work!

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
make ramdisk-on                                      # mount 6 GiB tmpfs for hot-plugged test images
make ramdisk-off                                     # unmount tmpfs (back to SSD/disk)
make start
make stop
make clean
```

### Hot-plugged Test Images: Disk vs. RAM (`tmpfs`)

By default, hot-plugged test disk images are created on disk under `build/winluks-test/`
(override with `TEST_WORK=/path`, `WLTEST_WORK=/path`, or `--work /path`). Both `make test`
and `wltest` print on startup whether the work directory is backed by **RAM (`tmpfs`)** or
**disk**.

To avoid SSD wear and speed up sync-heavy USB tests, mount a `tmpfs` RAM disk before running
tests (the Windows OS image `vm/windows.qcow2` stays on disk):

```bash
make ramdisk-on                   # mounts 6G tmpfs at build/winluks-test (override RAMDISK_SIZE=10G for F12 hibernation)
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
