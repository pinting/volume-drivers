# WinBtrfs: bugs found and fixed

These bugs were found by testing WinBtrfs on Windows 11 in a KVM virtual machine, on plain disks and inside
WinLUKS volumes, with this repository's harness (`tests/`). Each fix is one commit in the `btrfs` submodule, on top of
upstream WinBtrfs. All of them are WinBtrfs's own code; no code was taken from Linux or other GPL sources.

The test named after each bug (B2, B5, ...) is in `tests/suites/btrfs/features.go`. Each one fails if its bug comes
back. "btrfs check" means btrfs-progs' `btrfs check --readonly` on the disk image after the test.

## Security

| Commit | What went wrong | Cause | Found by |
|---|---|---|---|
| `2a4f8fd8` | A standard user could read a file in a directory that `icacls /inheritance:r /grant Administrators:... SYSTEM:...` had closed to everyone else. | The root's DACL had no SE_DACL_AUTO_INHERITED, and new files got their SDs without SEF_DACL_AUTO_INHERIT. Windows then can't tell inherited ACEs from explicit ones, and protecting the directory's DACL kept the inherited ones (Users: read) as explicit. | F8 (file security as a standard user) |

## Data loss and corruption

| Commit | What went wrong | Cause | Found by |
|---|---|---|---|
| `5580bc00` | A file cut short within a sector and then extended showed its old data again, not zeros. | truncate_file didn't zero the rest of the last sector. | fsx, B8 |
| `3206b83a` | Files a program had been told were safe (FlushFileBuffers) were gone after a power cut. | drv_flush_buffers wrote the data only. The metadata waited for the next commit (up to 30 s), the disk's cache wasn't flushed, and on a volume handle it did nothing. | B9 (power cuts with a volatile disk cache) |
| `5dddd585`, `eaed37b4` | A 1 GB volume accepted a 1.5 GB file. What didn't fit was lost, then every writer of the volume hung for good in CcCanIWrite. | Cached writes reserved no space (reserve_data_space added). The reserve must also leave the metadata reserve that test_not_full wants, or the next commit fails and the volume turns read-only. | B6 (fill and empty a 1 GB volume four times) |
| `1afd09a6` | After a volume was filled a few times it turned read-only, "wanting" 512 MB of metadata. | split_tree_at counted one node for a root split that makes two, so root_item.bytes_used underflowed. | B6 |
| `5071982d` | Once the whole device was allocated to chunks, writing out cached data failed although the chunks had MBs free. The lazy writer dropped the pages, so data already acknowledged was lost. | insert_extent and insert_prealloc_extent returned alloc_chunk's STATUS_DISK_FULL at once, so insert_chunk_fragmented (free space in pieces) was never tried. insert_chunk_fragmented could also loop forever. | B10 (writers against a model, then "disk full") |
| `ae35460d` | Snapshots deleted while their subvolume's files were written leaked about 20 MB each, until the volume was full. btrfs check: "block group used X but extent items used Y". | update_tree_extents, turning a FULL_BACKREF leaf's shared data ref into a normal one, took it out of ce->count / ce->old_count only if ce->refs had an entry for it. ce->count starts from the extent item's refs, so it stayed one too high, and flush_changed_extent never gave the space back. | B8, B10 |
| `08fb2033` | A balance while files were written, in a subvolume with snapshots, turned the volume read-only: "extent has refcount 1, trying to reduce by 2". | add_data_reloc_extent_item added 1 to the relocated extent item's refs for each SHARED_DATA_REF, not its count. A snapshot leaf holding two pieces of one extent has count 2. | B8 (debug build, log on the serial port) |
| `fe51014c` | Same scenario as above: a file could end up pointing at space the balance had freed. | balance_data_chunk pointed open files' extents at the new addresses only after its do_write. A dirty file is flushed in that do_write from its extent list, which rewrites all of its EXTENT_DATA items with the old addresses. | Code reading while fixing the bug above |
| `032c87fa` | Deleting a file that had space preallocated beyond its end (FileAllocationInformation, or an allocation size at create) leaked that space for good. btrfs check: "owner ref check failed". | Deletion, orphan cleanup and the rename of a file to a stream excised extents only up to the file's size, none at all at size 0. | F14 (HLK IfsTest), F15 (WinFsp suites) |
| `278aada8` | Creating a stream that existed, or a directory as a stream, corrupted the volume: directory entries with no or a garbage name and an index of 0 or a kernel address (btrfs check: "dir isize wrong", "name too long"). | create_stream handed the stream's file to the caller before its checks; each failure freed it and the caller freed it again. | F15 (winfstest), reproduced by hand |
| `4bd8ff5e` | Extended attributes set several at a time (at create, or with FileFullEaInformation) were stored wrong: each overwrote the last byte of the one before, and a byte of pool memory went to disk; reading them back gave wrong names and values. EaSize was also not what NTFS reports. | The stored list was packed without each name's terminating NUL. EaSize counted 4, then 5 + name + value per EA; NTFS counts each EA as a FILE_FULL_EA_INFORMATION padded to 4 bytes. | B3 (57 more of its tests pass) |
| `e6f19c2f` | Compressed writes failed with "disk full" while hundreds of MB were free: with 594 MB free in 128 KiB pieces, every 4 MiB unbuffered write to a compressed file (and so the lazy writer's writes of cached data). | write_compressed wanted all the compressed parts of a write in one piece of free space. They now go into one piece if there is one, otherwise each part (an extent of its own, at most 128 KiB) where there's room; and a write is compressed 32 parts at a time, so its buffers don't grow with it. | B11 |

## Crashes and hangs

| Commit | What went wrong | Cause | Found by |
|---|---|---|---|
| `e2dcacec` | Everything touching the volume hung under heavy cached writes. | FsRtlCopyWrite waited in CcCanIWrite while holding tree_lock shared. The flush thread then waited for it exclusively, and the lazy writer couldn't get it any more. | Stress tests |
| `d483edce` | The next mount after a volume was dismounted (after a format, for example) crashed: 0x13A in IopDeleteDevice or 0x3B in IopMountVolume. The device was never deleted, so the disk's driver couldn't unload. | Our device shared the mounted device's VPB, which the I/O manager freed with our device. The reference IopMountVolume takes was never released. | F4, B2 (unload) |
| `433aaae8` | The disk's driver (WinLUKS) still couldn't unload until a restart. | uninit detached the filter manager from our volume device, so it never freed its volume or its reference to the disk device. | F4, B2 (unload), object reference tracing |
| `2596e771` | After fsx (several handles to one file at once), the disk's driver (WinLUKS) couldn't unload: the dismounted volume stayed, waiting for two closes that never came. | drv_cleanup called CcUninitializeCacheMap only for the last handle of a file. The other handles' private cache maps kept the shared cache map, and with it the section and its file object, alive. | F2 (fsx, then the unload check), live kernel debugging |
| `38f3d30f` | The volume hung for good during fsx (about one run in ten). | A non-cached write took PagingIoResource before tree_lock and the main resource, for its flush and purge. The lazy writer takes them in the other order, so the two waited for each other. | F2 (kernel dump after an NMI) |
| `1bd14534` | Scrub crashed Windows (0x7E in RtlCompareMemory) on a damaged copy of a DUP tree block, which was also never repaired. | scrub_extent_dup counted present_devices for data only, then compared the good copy's bad_csums, which is NULL. | B5 (damage the disk, scrub, minidump) |
| `c53867d6` | Windows crashed at shutdown after a disk had been removed or a volume dismounted: 0x35, and with that fixed, 0xA in ExDeleteResourceLite. | remove_volume_child left the mounted volume's device entry pointing at the removed disk's freed device, and the shutdown flush sent it a read. Dismount and PnP removal kept Vcb->vde after the vde could be freed, and do_shutdown freed it again. | F14 and F2 (the shutdown after the run) |
| `f6f0512c` | After a dismount, a safe removal or a pulled disk, the disk's driver (WinLUKS) couldn't unload until a restart. | Mm keeps a closed file's data section, and the file object with it, so open_files never reached 0. Dismount and removal now purge every file's cache and close its sections. A close and a dismount could also both uninit the volume. | F18, F20, F6 |
| `207a498c` | When the disk under a WinLUKS volume was pulled out, the Btrfs volume stayed mounted on the deleted device, and WinLUKS couldn't unload until a restart. | verify_vcb failed the dismounting open with STATUS_NO_SUCH_DEVICE (not "user-induced") and did nothing else. Such a volume gets no PnP removal either. | F6 (USB pull), PnP trace and WinLUKS's log |
| `5104e66b` | Renaming or hard-linking to "file\name" bugchecked (0x3B in insert_dir_child_into_hash_lists). | The file was taken as the new parent directory. | B3 (WinBtrfs' own tests) |
| `1b2b1668` | Renaming an empty file to a stream of another bugchecked at the next flush (0x3B in set_xattr). | The stream's length was left uninitialized. | B3 |
| `ce1676e6` | Under Driver Verifier, Windows stopped (0xC4, 0x3C in invalidate_volumes) whenever a disk was pulled out, in every test. Snapshots, reflink copies and send failed there too. | Built with mingw-w64, whose headers declare IoFileObjectType dllimport, `*IoFileObjectType` is not the file object type but the first field of it: the type's list of objects. That is the type itself while the list is empty, so it worked by chance; under Driver Verifier Windows keeps the list, and every ObReferenceObjectByHandle failed with STATUS_OBJECT_TYPE_MISMATCH. | Driver Verifier (btrfs_luks_verifier) |

## Wrong results

| Commit | What went wrong | Cause | Found by |
|---|---|---|---|
| `0c8ee262` | Scrub reported wrong sectors as bad and missed the damaged one. | scrub_extent_dup compared sector j with `csum + j + csum_size`, not `csum + j * csum_size`. | B5 |
| `cfcc3b41` | A scrub queried right after it started returned the previous scrub's results ("0 errors") about one time in three. | query_scrub reported STOPPED until the scrub thread had counted the chunks. start_scrub now marks it running before starting the thread. | B5 |
| `c716cf91` | A Btrfs partition made on Linux, on a USB disk, was never mounted and got no drive letter. | volume_arrival left every volume of a hot-plug disk to Windows' own mount. But a partition of a type Windows doesn't know (MBR 0x83, GPT Linux) is a hidden volume that nothing else mounts. Now only volumes that aren't hidden are left to Windows. | All tests on plain Btrfs over USB |
| `e4a584bf` | After "fsutil volume dismount", files looked missing for as long as anyone had a file open. | The device's VPB still pointed at the dismounted volume, which refuses every open. The device now gets a new VPB, and the next open mounts the volume again. | F18 (25 dismounts with automatic remount) |
| `657bb886` | fsx failed now and then with "error 554" (STATUS_CANT_WAIT) on a plain WriteFile. | Cc and Mm can raise STATUS_CANT_WAIT out of a copy that was allowed to wait, and drv_write passed it on. Such writes are tried again. | F2, F19 (fsx) |
| `2d524b2e` | A file created with MAXIMUM_ALLOWED got a handle with no access: everything on it failed with STATUS_ACCESS_DENIED. | The desired access was granted as it came. | B3 (about 100 of its tests) |
| `1d2cb343` | FSCTL_FILESYSTEM_GET_STATISTICS returned zeros. Microsoft's IfsTest (FlushBuffersRootTest) fails on any disk it doesn't take for removable: the bytes written didn't grow over a flush of the volume. | A stub. Files' reads and writes are now counted when they go to the disk (paging and non-cached I/O, as NTFS counts them), and metadata writes as they are written. | F14 under LUKS (IfsTest waives the check on the hot-pluggable test disks) |
| `887766a3`, `7e75f03b`, `78a9ef55` | Rewriting a file through a mapped view failed with "disk full" (FlushViewOfFile: STATUS_DISK_FULL) on an almost empty volume: WinFsp's fsx, a 4 MB file on 1 GB, every run within 20000 operations. | Copy on write: what a write replaces is freed only by the next commit, every 30 s. Cached and non-cached writes reserve their space and commit when that fails; a mapped view's data reaches the disk unreserved, in paging writes that can't commit (they hold the locks a commit needs). The flush thread now commits early once the data allocated since the last commit reaches a quarter of what data could use then - but only after such an unreserved paging write (counting every write had it commit twice a second under HLK DiskIO, which then ran out of space). | F15 (WinFsp fsx, which fails on a plain disk too), F16 |
| `750a42d0` | The btrfs.compression property (`btrfs property set ... compression zstd`, or inherited from the directory) didn't compress anything; and a file whose first 128 KiB didn't compress was never compressed again, even with the property. | write_fcb_compressed looked only at the COMPRESS flag and the mount options; the NOCOMPRESS flag was set for an incompressible start regardless. Now the property asks for compression, a file with it doesn't get NOCOMPRESS, and setting it clears an old NOCOMPRESS. | B11 |
| `3dbfcab9` | FSCTL_GET_RETRIEVAL_POINTERS gave overlapping runs for partly overwritten extents, an empty run before every extent after the first (more runs than ExtentCount said), holes at LCN 0, and on overflow an ExtentCount larger than the runs returned. | Extents were measured by ram_bytes, not num_bytes; last_off was never updated in the second loop; disk_bytenr 0 wasn't treated as a hole. Rewritten as one pass. | B11 |

## Known, not fixed

- **Data written into a symlink.** WinBtrfs's own test program (reparse.cpp, "reparse5") turns a file into a relative
  symlink, then writes 4096 bytes into it. WinBtrfs keeps a POSIX symlink's target in the file's data, so the data
  replaces the target, as a regular extent. btrfs check then reports "inline file extent too large" (errors 8000). This
  is a design limit, not a corruption, and has no small fix.
- **int3 in debug builds.** commit_batch_list_root executes int3 under `_DEBUG` after handle_batch_collision fails.
  Without a debugger attached, the exception is caught in drv_write while tree_lock is held exclusively, so every thread
  hangs. Release builds don't have it.
- **Lock refused while files are open.** About one B5 run in 30 inside WinLUKS, locking the volume fails with
  c0000022 because WinBtrfs counts open files. It looked like Windows Defender scanning the volume's files. The harness
  now retries.
