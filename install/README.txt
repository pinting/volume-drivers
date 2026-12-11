Volume Drivers for Windows
https://github.com/pinting/volume-drivers

WARNING: experimental, test-signed kernel drivers. They can crash Windows and destroy what is
on your disks. Back up first.

THERE IS NO WARRANTY, to the extent permitted by applicable law. The drivers are provided "as
is", without warranty of any kind, express or implied. You use them entirely at your own risk.
To the extent permitted by applicable law, in no event will the authors, the copyright holders
or anyone who distributes these files be liable for any damages, including loss of data, damage
to hardware, lost profits and interrupted business, that arise from using them or from being
unable to use them, even if advised of the possibility of such damages. The licences below say
so in full. If you don't agree, don't install them.

Not affiliated with or endorsed by Microsoft or any other company.


Installing
----------

Turn off Secure Boot, hibernation and BitLocker, then run install.bat and restart. It turns on
Windows' test signing mode. See README.md in the source code for the details.


Licences
--------

These are separate programs, each under its own licence:

  luks\    WinLUKS    LGPL-2.1-or-later   luks\LICENSE
  ext4\    WinExt4    GPL-2.0-only        ext4\LICENSE
  btrfs\   WinBtrfs   LGPL-3.0-or-later   btrfs\LICENSE, btrfs\LICENSE.gpl3; what it contains
                                          of others: btrfs\README.md, LICENSE.zlib, LICENSE.zstd
  the rest            LGPL-2.1-or-later   LICENSE

WinBtrfs is by Mark Harmstone (https://github.com/maharmstone/btrfs). This is an unofficial
build of a fork with a few fixes (not stable yet): please don't report its problems upstream.

The complete source code of exactly these drivers is in the ZIP file whose name ends in
"-source", next to the one you downloaded.
