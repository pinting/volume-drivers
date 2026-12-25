// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// btrtest.exe: what WinBtrfs offers beyond files (its control codes; tests B4 to B6 and B17 to B19)
//   subvol <dir> <name>                  makes a subvolume
//   snapshot <subvolume> <dir> <name> [ro]  makes a snapshot of it
//   compress <file or dir>               turns compression on
//   nocow <dir>                          files made in it from now on are written in place, without checksums
//   info <file>                          "INFO subvol=N inode=N size=uncompressed/zlib/lzo/zstd"
//   reflink <from> <to>                  clones a file (its extents are shared)
//   scrub <letter>                       scrubs; "SCRUB errors=N recovered=N"
//   balance <letter> [convert to this metadata/data profile: single|dup]
//   balusage <letter> <from> <to>        balances the chunks that are so many percent full; "BALUSAGE chunks=N"
//   devices <letter>                     "DEVICE id=N size=N max=N disk=N missing=N", and what is allocated on each
//   adddev <letter> <disk number>        adds an empty disk to the file system
//   rmdev <letter> <device ID> [stop]    removes one, or stops that at once; "RMDEV status=N"
//   busy <letter> <device ID>            the device can't be removed while a scrub is running, and a dismount ends a balance,
//                                        also when a file is still open
//   resize <letter> <device ID> <size>   grows or shrinks one, 0: as far as the disk goes; "RESIZE status=N"
//   flush <letter>                       FlushFileBuffers of the whole volume; "FLUSH error=N"
//   fill <file>                          writes until the volume is full; "FILL bytes=N error=N"
//   stress <subvolume> <dir> <seed> <seconds> [ops]  writers against a model, snapshots of the subvolume (into dir) checked
//                                        against it, a balance on the way (test B10); "STRESS ops=N ..."; ops (to
//                                        narrow a failure down): letters of what is done, of "wutrdcvfsb" (write,
//                                        unbuffered, truncate, replace, delete, clone, verify, flush, snapshot, balance); k keeps the snapshots
//   fullstress <dir> [half]              writers fill the volume together, twice: what was written stays (B10);
//                                        half: every MiB half zeros (for a compressed directory)
//   fragcomp <root> flag|prop            fills the volume with 128 KiB files and deletes every other one, so the
//                                        free space is in 128 KiB pieces, then writes compressible data in 4 MiB
//                                        unbuffered writes into <root>\packed, compressed by the COMPRESS flag and
//                                        the zstd property (flag) or by the property alone, with the file's first
//                                        128 KiB incompressible (prop); reads it back; "FRAGCOMP written=N ..."
//   symwrite <file>                      makes <file> a relative symlink to "reparse1", then writes 4096 bytes through
//                                        the same handle (WinBtrfs' test reparse5); "SYMWRITE ..."
//   rpointers <file>                     FSCTL_GET_RETRIEVAL_POINTERS at once and two runs at a time: the same runs,
//                                        in order, up to the end of the file; "RPOINTERS runs=N"
//   reread <file> <times>                reads the file without the cache again and again: the driver's nonpaged memory must
//                                        not grow; "REREAD allocations=N to N"
//   inode <file> <octal mode> <uid> <gid>  sets what Linux knows of a file and Windows doesn't
//   stream <file or dir> <name> [value]  makes or replaces a named stream, or deletes it
//   mknod <dir> <name> b|c|p|s [major minor]  makes a block or character device, a FIFO or a socket (or a file: f, or a directory: d)
//   byid <dir>                           opens a file, dir, chr, blk, fifo, sock and sym in <dir> by ID and renames them
//   mknods <letter> <files>              many threads make files of the same names in <letter>:\mknods, with this request and
//                                        as usual, while the volume is flushed: each name goes to one of them; none is made
//                                        in a deleted directory; the driver forgets them, as it does other files; "MKNODS ..."
//   snapvolume <letter>                  asks for a snapshot of the volume's own handle, which has no subvolume: it's refused
//   oldhandles <letter>                  attributes set through a handle from before the subvolume became read-only, a subvolume in
//                                        a read-only one renamed and deleted, unknown inode flags, a stream made of the data of
//                                        a file with two names; "OLDHANDLES ..." and a line for each that is wrong
//   usage <letter>                       the sizes of all disks' parts of the chunks add up; "USAGE ..."
//   aclagain <file or dir> <SDDL>        sets the ACL as btrfs receive does, commits, removes it, and sets it again at once
//   send <stream> <dir> <subvolume> [parent|- [clone source]...]  sends a read-only subvolume into a file, as
//                                        btrfs send does, while files are made and deleted in <dir>; "SEND bytes=N reads=N"
//   sendcancel <subvolume> <times>       begins to send it and closes the handle again and again; while it's sent it can't
//                                        be made writable, afterwards it is; the driver's nonpaged memory must not grow
//   delsubvol <letter> <rounds>          deletes subvolumes while their files are open and mapped, goes on using the handles,
//                                        and asks for sends and snapshots of them; <letter>:\keep is a read-only subvolume
//                                        for that; "DELSUBVOL rounds=N free=N to N"
//   senddismount <letter> <subvolume>    dismounts the volume in the middle of a send, which then ends with an error
// Each ends with "<COMMAND>_OK" if it worked.

#define WIN32_NO_STATUS
#include <windows.h>
#undef WIN32_NO_STATUS
#include <winioctl.h>
#include <winternl.h>
#include <ntstatus.h>
#include <sddl.h>
#include <stdint.h>
#include <stdbool.h>
#include <stdarg.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <wchar.h>
#include "../../btrfs/src/btrfsioctl.h"

#define SECTOR_ 4096

NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
NTSTATUS NTAPI NtFsControlFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, ULONG, PVOID, ULONG, PVOID, ULONG);

static void die(const char* what) {
    fprintf(stderr, "FAIL %s: error %lu\n", what, GetLastError());
    exit(2);
}

static void check(NTSTATUS status, const char* what) {
    if (status < 0) {
        fprintf(stderr, "FAIL %s: %08lx\n", what, (unsigned long)status);
        exit(2);
    }
}

// WinBtrfs' control codes give an NTSTATUS of their own: not all have a Windows error
static NTSTATUS ctl(HANDLE h, ULONG code, void* in, ULONG inlen, void* out, ULONG outlen) {
    IO_STATUS_BLOCK iosb;

    return NtFsControlFile(h, NULL, NULL, NULL, &iosb, code, in, inlen, out, outlen);
}

static HANDLE open_path(const wchar_t* path, DWORD access, DWORD disposition) {
    HANDLE h = CreateFileW(path, access, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, disposition,
                           FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("open");

    return h;
}

// scrub, balance and send ask for it
static void enable_manage_volume(void) {
    TOKEN_PRIVILEGES tp = { .PrivilegeCount = 1 };
    HANDLE token;

    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES, &token) ||
        !LookupPrivilegeValueW(NULL, L"SeManageVolumePrivilege", &tp.Privileges[0].Luid))
        die("token");

    tp.Privileges[0].Attributes = SE_PRIVILEGE_ENABLED;

    if (!AdjustTokenPrivileges(token, FALSE, &tp, 0, NULL, NULL) || GetLastError() != ERROR_SUCCESS)
        die("AdjustTokenPrivileges");

    CloseHandle(token);
}

static HANDLE open_root(const wchar_t* letter) {
    wchar_t path[8];

    enable_manage_volume();
    swprintf(path, 8, L"%lc:\\", letter[0]);

    return open_path(path, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
}

static void make_subvol(const wchar_t* dir, const wchar_t* name) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_create_subvol, name) + n;
    btrfs_create_subvol* b = calloc(1, len + sizeof(WCHAR));
    HANDLE h = open_path(dir, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    b->namelen = (USHORT)n;

    memcpy(b->name, name, n);
    check(ctl(h, FSCTL_BTRFS_CREATE_SUBVOL, b, (ULONG)len, NULL, 0), "FSCTL_BTRFS_CREATE_SUBVOL");
    CloseHandle(h);
    free(b);
}

static int cmd_subvol(const wchar_t* dir, const wchar_t* name) {
    make_subvol(dir, name);
    printf("SUBVOL_OK\n");

    return 0;
}

static int cmd_snapshot(const wchar_t* subvol, const wchar_t* dir, const wchar_t* name, BOOL readonly) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_create_snapshot, name) + n;
    btrfs_create_snapshot* b = calloc(1, len + sizeof(WCHAR));
    HANDLE h = open_path(dir, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    b->subvol = open_path(subvol, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
    b->readonly = readonly;
    b->namelen = (uint16_t)n;

    memcpy(b->name, name, n);
    check(ctl(h, FSCTL_BTRFS_CREATE_SNAPSHOT, b, (ULONG)len, NULL, 0), "FSCTL_BTRFS_CREATE_SNAPSHOT");
    printf("SNAPSHOT_OK\n");

    return 0;
}

static int cmd_compress(const wchar_t* path) {
    HANDLE h = open_path(path, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_set_inode_info s = { 0 };
    btrfs_inode_info i;

    check(ctl(h, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &i, sizeof(i)), "FSCTL_BTRFS_GET_INODE_INFO");

    s.flags = i.flags | 0x800; // BTRFS_INODE_COMPRESS
    s.flags_changed = TRUE;
    s.compression_type = BTRFS_COMPRESS_ZSTD;
    s.compression_type_changed = TRUE;

    check(ctl(h, FSCTL_BTRFS_SET_INODE_INFO, &s, sizeof(s), NULL, 0), "FSCTL_BTRFS_SET_INODE_INFO");
    printf("COMPRESS_OK\n");

    return 0;
}

static int cmd_nocow(const wchar_t* path) {
    HANDLE h = open_path(path, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_set_inode_info s = { 0 };
    btrfs_inode_info i;

    check(ctl(h, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &i, sizeof(i)), "FSCTL_BTRFS_GET_INODE_INFO");

    s.flags = i.flags | 0x2; // BTRFS_INODE_NODATACOW
    s.flags_changed = TRUE;

    check(ctl(h, FSCTL_BTRFS_SET_INODE_INFO, &s, sizeof(s), NULL, 0), "FSCTL_BTRFS_SET_INODE_INFO");
    printf("NOCOW_OK\n");

    return 0;
}

static int cmd_info(const wchar_t* path) {
    HANDLE h = open_path(path, FILE_READ_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_inode_info i;

    check(ctl(h, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &i, sizeof(i)), "FSCTL_BTRFS_GET_INODE_INFO");
    printf("INFO subvol=%llu inode=%llu size=%llu/%llu/%llu/%llu\nINFO_OK\n", (unsigned long long)i.subvol,
           (unsigned long long)i.inode, (unsigned long long)i.disk_size_uncompressed, (unsigned long long)i.disk_size_zlib,
           (unsigned long long)i.disk_size_lzo, (unsigned long long)i.disk_size_zstd);

    return 0;
}

static int cmd_reflink(const wchar_t* from, const wchar_t* to) {
    struct { HANDLE file; LARGE_INTEGER from, to, count; } d; // DUPLICATE_EXTENTS_DATA
    HANDLE t = open_path(to, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);
    FILE_END_OF_FILE_INFO eof;
    LARGE_INTEGER size;
    DWORD ret;

    d.file = open_path(from, GENERIC_READ, OPEN_EXISTING);

    if (!GetFileSizeEx(d.file, &size))
        die("GetFileSizeEx");

    eof.EndOfFile = size;

    if (!SetFileInformationByHandle(t, FileEndOfFileInfo, &eof, sizeof(eof)))
        die("FileEndOfFileInfo");

    d.from.QuadPart = d.to.QuadPart = 0;
    d.count.QuadPart = (size.QuadPart + 4095) & ~4095LL;

    if (size.QuadPart && !DeviceIoControl(t, CTL_CODE(FILE_DEVICE_FILE_SYSTEM, 209, METHOD_BUFFERED, FILE_WRITE_DATA), &d, sizeof(d), NULL, 0, &ret, NULL))
        die("FSCTL_DUPLICATE_EXTENTS_TO_FILE");

    printf("REFLINK_OK\n");

    return 0;
}

static int cmd_scrub(const wchar_t* letter) {
    const ULONG len = 1 << 20;
    btrfs_query_scrub* q = calloc(1, len);
    HANDLE h = open_root(letter);
    unsigned int recovered = 0, count = 0;

    check(ctl(h, FSCTL_BTRFS_START_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_START_SCRUB");

    for (;;) {
        check(ctl(h, FSCTL_BTRFS_QUERY_SCRUB, NULL, 0, q, len), "FSCTL_BTRFS_QUERY_SCRUB");

        if (q->status == BTRFS_SCRUB_STOPPED)
            break;

        Sleep(200);
    }

    check(q->error, "scrub");

    for (btrfs_scrub_error* e = &q->errors; count < q->num_errors; e = (btrfs_scrub_error*)((uint8_t*)e + e->next_entry)) {
        count++;
        recovered += e->recovered != 0;

        printf("%s error at %llx: %s\n", e->is_metadata ? "metadata" : "data", (unsigned long long)e->address,
               e->recovered ? "recovered" : "not recovered");

        if (!e->next_entry)
            break;
    }

    printf("SCRUB errors=%lu recovered=%u\nSCRUB_OK\n", (unsigned long)q->num_errors, recovered);

    return 0;
}

// Waits until a balance, a removal or a shrinking is over, and returns how it ended. With stop, it's stopped as soon as it
// knows which chunks to move.
static NTSTATUS wait_balance(HANDLE h, bool stop) {
    btrfs_query_balance q;

    for (;;) {
        check(ctl(h, FSCTL_BTRFS_QUERY_BALANCE, NULL, 0, &q, sizeof(q)), "FSCTL_BTRFS_QUERY_BALANCE");

        if (!(q.status & (BTRFS_BALANCE_RUNNING | BTRFS_BALANCE_PAUSED)))
            return q.status & BTRFS_BALANCE_ERROR ? q.error : STATUS_SUCCESS;

        if (stop && q.total_chunks) {
            printf("STOPPED with %llu of %llu chunks left\n", (unsigned long long)q.chunks_left, (unsigned long long)q.total_chunks);
            ctl(h, FSCTL_BTRFS_STOP_BALANCE, NULL, 0, NULL, 0); // (refused if it has just ended)

            stop = false;
        }

        Sleep(stop ? 1 : 200);
    }
}

static void balance(const wchar_t* letter, const wchar_t* profile) {
    HANDLE h = open_root(letter);
    btrfs_start_balance b = { 0 };

    for (int i = 0; i < 3; i++) {
        b.opts[i].flags = BTRFS_BALANCE_OPTS_ENABLED;

        if (profile) {
            b.opts[i].flags |= BTRFS_BALANCE_OPTS_CONVERT;
            b.opts[i].convert = wcscmp(profile, L"dup") ? BTRFS_AVAIL_ALLOC_BIT_SINGLE : 0x20; // BLOCK_FLAG_DUPLICATE
        }
    }

    check(ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0), "FSCTL_BTRFS_START_BALANCE");
    check(wait_balance(h, false), "balance");
    CloseHandle(h);
}

static int cmd_balance(const wchar_t* letter, const wchar_t* profile) {
    balance(letter, profile);
    printf("BALANCE_OK\n");

    return 0;
}

static int cmd_balusage(const wchar_t* letter, int from, int to) {
    HANDLE h = open_root(letter);
    btrfs_start_balance b = { 0 };
    btrfs_query_balance q;

    for (int i = 0; i < 3; i++) {
        b.opts[i].flags = BTRFS_BALANCE_OPTS_ENABLED | BTRFS_BALANCE_OPTS_USAGE;
        b.opts[i].usage_start = (uint8_t)from;
        b.opts[i].usage_end = (uint8_t)to;
    }

    check(ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0), "FSCTL_BTRFS_START_BALANCE");

    // (how many chunks it takes is known once it has looked at all of them)
    uint64_t total = 0;

    do {
        check(ctl(h, FSCTL_BTRFS_QUERY_BALANCE, NULL, 0, &q, sizeof(q)), "FSCTL_BTRFS_QUERY_BALANCE");

        if (q.status & BTRFS_BALANCE_RUNNING && q.total_chunks > total)
            total = q.total_chunks;

        Sleep(1);
    } while (q.status & (BTRFS_BALANCE_RUNNING | BTRFS_BALANCE_PAUSED));

    if (q.status & BTRFS_BALANCE_ERROR)
        check(q.error, "balance");

    printf("BALUSAGE chunks=%llu\nBALUSAGE_OK\n", (unsigned long long)total);

    return 0;
}

static int cmd_devices(const wchar_t* letter) {
    const ULONG len = 1 << 16;
    uint8_t* buf = calloc(1, len);
    HANDLE h = open_root(letter);

    check(ctl(h, FSCTL_BTRFS_GET_DEVICES, NULL, 0, buf, len), "FSCTL_BTRFS_GET_DEVICES");

    for (btrfs_device* d = (btrfs_device*)buf;; d = (btrfs_device*)((uint8_t*)d + d->next_entry)) {
        printf("DEVICE id=%llu size=%llu max=%llu disk=%lu missing=%d\n", (unsigned long long)d->dev_id, (unsigned long long)d->size,
               (unsigned long long)d->max_size, (unsigned long)d->device_number, d->missing != 0);

        if (!d->next_entry)
            break;
    }

    if (!ctl(h, FSCTL_BTRFS_GET_USAGE, NULL, 0, buf, len)) {
        for (btrfs_usage* u = (btrfs_usage*)buf;; u = (btrfs_usage*)((uint8_t*)u + u->next_entry)) {
            printf("USAGE type=%llx size=%llu used=%llu", (unsigned long long)u->type, (unsigned long long)u->size, (unsigned long long)u->used);

            for (uint64_t i = 0; i < u->num_devices; i++) {
                printf(" %llu:%llu", (unsigned long long)u->devices[i].dev_id, (unsigned long long)u->devices[i].alloc);
            }

            printf("\n");

            if (!u->next_entry)
                break;
        }
    }

    printf("DEVICES_OK\n");

    return 0;
}

static int cmd_adddev(const wchar_t* letter, const wchar_t* disk) {
    wchar_t path[40];
    HANDLE d, h;

    enable_manage_volume();
    swprintf(path, 40, L"\\\\.\\PhysicalDrive%ls", disk);

    d = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (d == INVALID_HANDLE_VALUE)
        die("opening the disk");

    h = open_root(letter);

    check(ctl(h, FSCTL_BTRFS_ADD_DEVICE, &d, sizeof(d), NULL, 0), "FSCTL_BTRFS_ADD_DEVICE");
    printf("ADDDEV_OK\n");

    return 0;
}

static int cmd_rmdev(const wchar_t* letter, uint64_t id, bool stop) {
    HANDLE h = open_root(letter);

    check(ctl(h, FSCTL_BTRFS_REMOVE_DEVICE, &id, sizeof(id), NULL, 0), "FSCTL_BTRFS_REMOVE_DEVICE");
    printf("RMDEV status=%08lx\nRMDEV_OK\n", (unsigned long)wait_balance(h, stop));

    return 0;
}

// The scrub and the balance are paused, so that they can't be over too early.
static int cmd_busy(const wchar_t* letter, uint64_t id) {
    btrfs_start_balance b = { 0 };
    btrfs_query_balance q;
    btrfs_query_scrub* s = calloc(1, 1 << 20);
    HANDLE h = open_root(letter), v;
    wchar_t path[8];
    NTSTATUS status;
    DWORD ret;

    check(ctl(h, FSCTL_BTRFS_START_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_START_SCRUB");
    check(ctl(h, FSCTL_BTRFS_PAUSE_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_PAUSE_SCRUB");

    status = ctl(h, FSCTL_BTRFS_REMOVE_DEVICE, &id, sizeof(id), NULL, 0);

    if (status != STATUS_DEVICE_NOT_READY) {
        printf("FAIL removing a device during a scrub: %08lx\n", (unsigned long)status);

        return 1;
    }

    check(ctl(h, FSCTL_BTRFS_STOP_SCRUB, NULL, 0, NULL, 0), "FSCTL_BTRFS_STOP_SCRUB");

    do {
        Sleep(100);
        check(ctl(h, FSCTL_BTRFS_QUERY_SCRUB, NULL, 0, s, 1 << 20), "FSCTL_BTRFS_QUERY_SCRUB");
    } while (s->status != BTRFS_SCRUB_STOPPED);

    for (int i = 0; i < 3; i++) {
        b.opts[i].flags = BTRFS_BALANCE_OPTS_ENABLED;
    }

    for (int i = 0; (status = ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0)) == STATUS_DEVICE_NOT_READY && i < 50; i++) {
        Sleep(100); // (the scrub's thread is about to end)
    }

    check(status, "FSCTL_BTRFS_START_BALANCE");
    check(ctl(h, FSCTL_BTRFS_PAUSE_BALANCE, NULL, 0, NULL, 0), "FSCTL_BTRFS_PAUSE_BALANCE");

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    v = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (v == INVALID_HANDLE_VALUE || !DeviceIoControl(v, FSCTL_DISMOUNT_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
        die("dismounting");

    CloseHandle(v);

    // h keeps the old volume
    status = ctl(h, FSCTL_BTRFS_QUERY_BALANCE, NULL, 0, &q, sizeof(q));

    if (status >= 0 && q.status & (BTRFS_BALANCE_RUNNING | BTRFS_BALANCE_PAUSED)) {
        printf("FAIL the dismounted volume's balance goes on\n");

        return 1;
    }

    printf("BUSY query=%08lx\nBUSY_OK\n", (unsigned long)status);

    return 0;
}

static int cmd_flush(const wchar_t* letter) {
    wchar_t path[8];
    HANDLE v;

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    v = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (v == INVALID_HANDLE_VALUE)
        die("opening the volume");

    printf("FLUSH error=%lu\nFLUSH_OK\n", FlushFileBuffers(v) ? 0 : GetLastError());
    CloseHandle(v);

    return 0;
}

static int cmd_resize(const wchar_t* letter, uint64_t id, uint64_t size) {
    HANDLE h = open_root(letter);
    btrfs_resize r = { .device = id, .size = size };
    NTSTATUS status = ctl(h, FSCTL_BTRFS_RESIZE, &r, sizeof(r), NULL, 0);

    if (status == STATUS_MORE_PROCESSING_REQUIRED) // what's behind the new end is being moved
        status = wait_balance(h, false);

    printf("RESIZE status=%08lx\nRESIZE_OK\n", (unsigned long)status);

    return 0;
}

static int cmd_fill(const wchar_t* path) {
    const DWORD sz = 1 << 20;
    uint8_t* buf = malloc(sz);
    HANDLE h = open_path(path, GENERIC_WRITE, CREATE_ALWAYS);
    unsigned long long total = 0;
    DWORD ret, err = 0;

    for (;; total += ret) {
        for (DWORD i = 0; i < sz; i++) // (not to be compressed away)
            buf[i] = (uint8_t)(rand() >> 4);

        if (!WriteFile(h, buf, sz, &ret, NULL)) {
            err = GetLastError();

            break;
        }

        if (total > 8ULL << 30) // (more than any test's volume holds: writes that are lost are reported as done)
            break;
    }

    CloseHandle(h);
    printf("FILL bytes=%llu error=%lu\n%s\n", total, (unsigned long)err, err == ERROR_DISK_FULL ? "FILL_OK" : "FILL_FAIL");

    return 0;
}

// ---- compression into fragmented free space ----

// 4 KiB blocks: random ones, and ones of a repeated random byte - about half compressible
static void fcomp_fill(uint8_t* p, uint32_t n, uint64_t seed, bool random) {
    for (uint32_t b = 0; b < n; b += SECTOR_) {
        uint64_t x = (seed * 0x100000001b3ULL + b) | 1;

        if (random || ((b / SECTOR_) + seed) % 2) {
            for (uint32_t i = 0; i < SECTOR_; i += 8) {
                x ^= x << 13; x ^= x >> 7; x ^= x << 17;

                memcpy(p + b + i, &x, 8);
            }
        } else
            memset(p + b, (int)(x & 0xff), SECTOR_);
    }
}

static int cmd_fragcomp(const wchar_t* root, bool prop) {
    const DWORD piece = 128 << 10, wsize = 4 << 20;
    wchar_t path[MAX_PATH];
    uint8_t* buf = VirtualAlloc(NULL, wsize, MEM_COMMIT, PAGE_READWRITE);
    uint8_t* rbuf = VirtualAlloc(NULL, wsize, MEM_COMMIT, PAGE_READWRITE);
    unsigned long nfiles = 0, deleted = 0, writes = 0, failed = 0, bad = 0;
    ULARGE_INTEGER freeb;
    uint64_t target, written = 0;
    DWORD ret, err = 0;
    HANDLE h;

    swprintf(path, MAX_PATH, L"%ls\\frag", root);
    CreateDirectoryW(path, NULL);
    swprintf(path, MAX_PATH, L"%ls\\packed", root);
    CreateDirectoryW(path, NULL);

    // 128 KiB files until the volume is full: every chunk is allocated then
    for (;; nfiles++) {
        swprintf(path, MAX_PATH, L"%ls\\frag\\%06lu", root, nfiles);

        h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING | FILE_FLAG_WRITE_THROUGH, NULL);

        if (h == INVALID_HANDLE_VALUE) {
            err = GetLastError();

            break;
        }

        fcomp_fill(buf, piece, nfiles, true);

        if (!WriteFile(h, buf, piece, &ret, NULL) || ret != piece) {
            err = GetLastError();

            CloseHandle(h);
            DeleteFileW(path);

            break;
        }

        CloseHandle(h);
    }

    // every other one away: the free space is in pieces of 128 KiB
    for (unsigned long i = 0; i < nfiles; i += 2) {
        swprintf(path, MAX_PATH, L"%ls\\frag\\%06lu", root, i);

        if (DeleteFileW(path))
            deleted++;
    }

    swprintf(path, MAX_PATH, L"\\\\.\\%lc:", root[0]);

    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE || !FlushFileBuffers(h)) // (a commit: what was freed can be used)
        die("flushing the volume");

    CloseHandle(h);

    swprintf(path, MAX_PATH, L"%ls\\packed", root);

    {
        HANDLE d = open_path(path, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
        btrfs_set_inode_info si = { 0 };
        btrfs_inode_info ii;

        check(ctl(d, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &ii, sizeof(ii)), "FSCTL_BTRFS_GET_INODE_INFO");

        if (!prop) {
            si.flags = ii.flags | 0x800; // BTRFS_INODE_COMPRESS
            si.flags_changed = TRUE;
        }

        si.compression_type = BTRFS_COMPRESS_ZSTD;
        si.compression_type_changed = TRUE;

        check(ctl(d, FSCTL_BTRFS_SET_INODE_INFO, &si, sizeof(si), NULL, 0), "FSCTL_BTRFS_SET_INODE_INFO");
        CloseHandle(d);
    }

    if (!GetDiskFreeSpaceExW(root, &freeb, NULL, NULL))
        die("GetDiskFreeSpaceEx");

    target = (freeb.QuadPart / 4) & ~(uint64_t)(wsize - 1); // compressed, it takes an eighth of the free space

    swprintf(path, MAX_PATH, L"%ls\\packed\\big.bin", root);

    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING | FILE_FLAG_WRITE_THROUGH, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("creating big.bin");

    for (uint64_t off = 0; off < target; off += wsize) {
        LARGE_INTEGER li;

        fcomp_fill(buf, wsize, off / SECTOR_ + 1, false);

        if (prop && off == 0)
            fcomp_fill(buf, piece, 7, true); // an incompressible start (a disk image's header, say)

        li.QuadPart = off;

        SetFilePointerEx(h, li, NULL, FILE_BEGIN);

        writes++;

        if (!WriteFile(h, buf, wsize, &ret, NULL) || ret != wsize) {
            if (!failed++)
                printf("FRAGCOMP write at %llu failed: error %lu\n", (unsigned long long)off, GetLastError());

            continue;
        }

        written += wsize;
    }

    if (!FlushFileBuffers(h))
        die("FlushFileBuffers big.bin");

    for (uint64_t off = 0; off < target; off += wsize) {
        LARGE_INTEGER li;

        fcomp_fill(buf, wsize, off / SECTOR_ + 1, false);

        if (prop && off == 0)
            fcomp_fill(buf, piece, 7, true);

        li.QuadPart = off;

        SetFilePointerEx(h, li, NULL, FILE_BEGIN);

        if (!ReadFile(h, rbuf, wsize, &ret, NULL) || ret != wsize || memcmp(buf, rbuf, wsize)) {
            if (!bad++)
                printf("FRAGCOMP read at %llu differs\n", (unsigned long long)off);
        }
    }

    CloseHandle(h);

    {
        HANDLE f = open_path(path, FILE_READ_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
        btrfs_inode_info ii;

        check(ctl(f, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &ii, sizeof(ii)), "FSCTL_BTRFS_GET_INODE_INFO");
        CloseHandle(f);
        printf("FRAGCOMP files=%lu (error %lu) deleted=%lu free=%llu written=%llu writes=%lu failed=%lu bad=%lu "
               "size=%llu/%llu/%llu/%llu flags=%llx\n", nfiles, (unsigned long)err, deleted,
               (unsigned long long)freeb.QuadPart, (unsigned long long)written, writes, failed, bad,
               (unsigned long long)ii.disk_size_uncompressed, (unsigned long long)ii.disk_size_zlib,
               (unsigned long long)ii.disk_size_lzo, (unsigned long long)ii.disk_size_zstd, (unsigned long long)ii.flags);

        // compressed: zstd takes most of it (an uncompressed part is a part that didn't compress)
        if (failed == 0 && bad == 0 && err == ERROR_DISK_FULL && ii.disk_size_zstd > ii.disk_size_uncompressed &&
            !(ii.flags & 0x8)) // BTRFS_INODE_NOCOMPRESS
            printf("FRAGCOMP_OK\n");
    }

    VirtualFree(buf, 0, MEM_RELEASE);
    VirtualFree(rbuf, 0, MEM_RELEASE);

    return 0;
}

// ---- a symlink written to (reparse5) ----

static int cmd_symwrite(const wchar_t* path) {
    static const wchar_t target[] = L"reparse1";
    const USHORT tlen = (USHORT)(wcslen(target) * sizeof(wchar_t));
    uint8_t rbuf[512] = { 0 }, data[4096];
    struct {
        ULONG tag;
        USHORT datalen, reserved;
        USHORT subst_off, subst_len, print_off, print_len;
        ULONG flags;
        wchar_t names[1];
    }* r = (void*)rbuf;

    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);
    DWORD ret;
    LARGE_INTEGER size;

    if (h == INVALID_HANDLE_VALUE)
        die("creating the file");

    r->tag = IO_REPARSE_TAG_SYMLINK;
    r->subst_off = 0;
    r->subst_len = tlen;
    r->print_off = tlen;
    r->print_len = tlen;
    r->flags = 1; // SYMLINK_FLAG_RELATIVE

    memcpy(r->names, target, tlen);
    memcpy((uint8_t*)r->names + tlen, target, tlen);

    r->datalen = (USHORT)(offsetof(__typeof__(*r), names) - 8 + 2 * tlen);

    if (!DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, r, r->datalen + 8, NULL, 0, &ret, NULL))
        die("FSCTL_SET_REPARSE_POINT");

    for (int i = 0; i < 4096; i++)
        data[i] = (uint8_t)(rand() >> 3);

    if (!WriteFile(h, data, sizeof(data), &ret, NULL) || ret != sizeof(data))
        die("WriteFile");

    GetFileSizeEx(h, &size);
    CloseHandle(h);
    printf("SYMWRITE size=%lld\nSYMWRITE_OK\n", (long long)size.QuadPart);

    return 0;
}

// ---- FSCTL_GET_RETRIEVAL_POINTERS ----

static int cmd_rpointers(const wchar_t* path) {
    HANDLE h = open_path(path, FILE_READ_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    static uint8_t big[1 << 20];
    uint8_t small[sizeof(RETRIEVAL_POINTERS_BUFFER) + sizeof(LARGE_INTEGER) * 2];
    RETRIEVAL_POINTERS_BUFFER *b = (RETRIEVAL_POINTERS_BUFFER*)big, *s = (RETRIEVAL_POINTERS_BUFFER*)small;
    STARTING_VCN_INPUT_BUFFER in;
    LARGE_INTEGER size;
    DWORD ret, cluster, x, y, z;
    wchar_t root[4] = { path[0], L':', L'\\', 0 };
    unsigned long i = 0, n, problems = 0;
    int64_t vcn;

    if (!GetFileSizeEx(h, &size) || !GetDiskFreeSpaceW(root, &x, &cluster, &y, &z))
        die("sizes");

    cluster *= x;

    in.StartingVcn.QuadPart = 0;

    if (!DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &in, sizeof(in), big, sizeof(big), &ret, NULL))
        die("FSCTL_GET_RETRIEVAL_POINTERS");

    n = b->ExtentCount;

    if (ret != offsetof(RETRIEVAL_POINTERS_BUFFER, Extents) + n * sizeof(b->Extents[0])) {
        printf("RPOINTERS %lu runs in %lu bytes\n", n, (unsigned long)ret);

        problems++;
    }

    vcn = b->StartingVcn.QuadPart;

    if (vcn != 0) {
        printf("RPOINTERS starts at VCN %lld\n", (long long)vcn);

        problems++;
    }

    for (unsigned long k = 0; k < n; k++) {
        if (b->Extents[k].NextVcn.QuadPart <= vcn) {
            printf("RPOINTERS run %lu goes back: %lld after %lld\n", k, (long long)b->Extents[k].NextVcn.QuadPart, (long long)vcn);

            problems++;
        }

        vcn = b->Extents[k].NextVcn.QuadPart;
    }

    if (vcn * cluster < size.QuadPart) {
        printf("RPOINTERS runs end at VCN %lld, before the end of the file (%lld bytes)\n", (long long)vcn, (long long)size.QuadPart);

        problems++;
    }

    // two at a time, from where the last answer ended
    in.StartingVcn.QuadPart = 0;

    for (;;) {
        BOOL ok = DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &in, sizeof(in), small, sizeof(small), &ret, NULL);
        DWORD e = ok ? 0 : GetLastError();

        if (!ok && e != ERROR_MORE_DATA) {
            if (e != ERROR_HANDLE_EOF || i != n) {
                printf("RPOINTERS at VCN %lld: error %lu after %lu runs of %lu\n", (long long)in.StartingVcn.QuadPart, (unsigned long)e, i, n);

                problems++;
            }

            break;
        }

        for (DWORD k = 0; k < s->ExtentCount; k++, i++) {
            if (i >= n || s->Extents[k].NextVcn.QuadPart != b->Extents[i].NextVcn.QuadPart || s->Extents[k].Lcn.QuadPart != b->Extents[i].Lcn.QuadPart) {
                printf("RPOINTERS run %lu differs two at a time\n", i);

                problems++;

                goto done;
            }

            in.StartingVcn = s->Extents[k].NextVcn;
        }

        if (ok || s->ExtentCount == 0) {
            if (ok && i != n) {
                printf("RPOINTERS two at a time: %lu runs of %lu\n", i, n);

                problems++;
            }

            break;
        }
    }

done:
    CloseHandle(h);
    printf("RPOINTERS runs=%lu\n", n);

    if (!problems)
        printf("RPOINTERS_OK\n");

    return 0;
}

// ---- stress (B10) ----
//
// Writers work on files of their own and keep what each should hold in memory: writes (cached, and now and then
// unbuffered, on the same files), truncation and extension, replacement by a rename, deletion, clones of ranges of
// another of their files, flushes; and they read files back against the model. Now and then the writers are held
// back and the subvolume is snapshotted, with the model's hashes; the snapshots are checked later, and half of them
// deleted while the writers go on. Halfway through, a balance.

#define SWRITERS 4
#define SFILES 10
#define SMAX (4u << 20)
#define SSNAPS 256
#define SECTOR 4096
#define RBUF (1u << 20)

typedef struct {
    uint8_t* data;              // SMAX bytes, zero from len on
    uint32_t len;
    bool exists;
} sfile;

typedef struct {
    int id;
    uint64_t rng;
    sfile f[SFILES];
    unsigned long ops, reads;
    uint8_t* buf;               // SMAX bytes, page aligned (for unbuffered writes)
    uint8_t* rbuf;              // RBUF bytes
} swriter;

typedef struct {
    bool exists[SWRITERS][SFILES];
    uint32_t len[SWRITERS][SFILES];
    uint64_t hash[SWRITERS][SFILES];
    int state;                  // 0 none, 1 taken, 2 checked, 3 deleted
} ssnap;

static SRWLOCK slock = SRWLOCK_INIT;
static volatile LONG sstop, sfailed;
static const wchar_t *ssub, *ssnapdir;
static swriter sw[SWRITERS];
static ssnap snaps[SSNAPS];
static int nsnaps;
static unsigned long schecked, sdeleted;
static uint8_t* scheckbuf;      // RBUF bytes, for the snapshot checks
static const wchar_t* sops = L"wutrdcvfsb";

static bool sdo(wchar_t op) {
    return wcschr(sops, op) != NULL;
}

static void sfail(const char* fmt, ...) {
    DWORD err = GetLastError();
    va_list ap;

    va_start(ap, fmt);
    fprintf(stderr, "STRESS FAIL: ");
    vfprintf(stderr, fmt, ap);
    fprintf(stderr, " (last error %lu)\n", err);
    va_end(ap);
    InterlockedExchange(&sfailed, 1);
    InterlockedExchange(&sstop, 1);
}

static uint64_t rnd(uint64_t* s) {
    *s ^= *s >> 12;
    *s ^= *s << 25;
    *s ^= *s >> 27;

    return *s * 0x2545F4914F6CDD1DULL;
}

static uint32_t below(uint64_t* s, uint32_t n) {
    return n ? (uint32_t)(rnd(s) % n) : 0;
}

static void randbytes(uint64_t* s, uint8_t* p, uint32_t n) {
    for (uint32_t i = 0; i < n; i += 8) {
        uint64_t v = rnd(s);

        memcpy(p + i, &v, n - i < 8 ? n - i : 8);
    }
}

#define FNV_START 0xcbf29ce484222325ULL

static uint64_t fnv(uint64_t h, const uint8_t* p, size_t n) {
    for (size_t i = 0; i < n; i++)
        h = (h ^ p[i]) * 0x100000001b3ULL;

    return h;
}

static void spath(wchar_t* out, const wchar_t* dir, int w, int f, const wchar_t* ext) {
    swprintf(out, MAX_PATH, L"%ls\\w%d_%d.%ls", dir, w, f, ext);
}

static HANDLE sopen(const wchar_t* path, DWORD access, DWORD disp, DWORD flags) {
    return CreateFileW(path, access, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, disp, flags, NULL);
}

static bool swrite_at(HANDLE h, uint64_t off, const uint8_t* p, uint32_t n) {
    OVERLAPPED o = { 0 };
    DWORD done;
    o.Offset = (DWORD)off;
    o.OffsetHigh = (DWORD)(off >> 32);

    return WriteFile(h, p, n, &done, &o) && done == n;
}

static bool sread_at(HANDLE h, uint64_t off, uint8_t* p, uint32_t n, DWORD* got) {
    OVERLAPPED o = { 0 };
    o.Offset = (DWORD)off;
    o.OffsetHigh = (DWORD)(off >> 32);
    *got = 0;

    if (!ReadFile(h, p, n, got, &o))
        return GetLastError() == ERROR_HANDLE_EOF;

    return true;
}

static bool sset_size(HANDLE h, uint64_t size) {
    FILE_END_OF_FILE_INFO eof;
    eof.EndOfFile.QuadPart = (LONGLONG)size;

    return SetFileInformationByHandle(h, FileEndOfFileInfo, &eof, sizeof(eof));
}

static void model_resize(sfile* f, uint32_t len) {
    if (len < f->len)
        memset(f->data + len, 0, f->len - len);

    f->len = len;
}

// Reads file f of writer w in dir and compares it with data (the model), or with hash (a snapshot's).
static void sverify(int w, int f, const wchar_t* dir, bool exists, uint32_t len, const uint8_t* data, uint64_t hash, uint8_t* rbuf) {
    wchar_t path[MAX_PATH];
    HANDLE h;
    LARGE_INTEGER size;
    DWORD got;
    uint64_t hh = FNV_START;

    spath(path, dir, w, f, L"bin");

    h = sopen(path, GENERIC_READ, OPEN_EXISTING, 0);

    if (h == INVALID_HANDLE_VALUE) {
        if (exists || GetLastError() != ERROR_FILE_NOT_FOUND)
            sfail("%ls: can't open (it should %s)", path, exists ? "be there" : "not be there");

        return;
    }

    if (!exists) {
        sfail("%ls: there, but it was deleted", path);
        CloseHandle(h);

        return;
    }

    if (!GetFileSizeEx(h, &size) || size.QuadPart != len) {
        sfail("%ls: %lld bytes, not %lu", path, (long long)size.QuadPart, (unsigned long)len);
        CloseHandle(h);

        return;
    }

    for (uint32_t pos = 0; pos < len; ) {
        uint32_t n = len - pos < RBUF ? len - pos : RBUF;

        if (!sread_at(h, pos, rbuf, n, &got) || got != n) {
            sfail("%ls: read %lu bytes at %lu, got %lu", path, (unsigned long)n, (unsigned long)pos, (unsigned long)got);
            CloseHandle(h);

            return;
        }

        if (data && memcmp(rbuf, data + pos, n)) {
            uint32_t k = 0;

            while (rbuf[k] == data[pos + k])
                k++;

            sfail("%ls: differs at byte %lu of %lu", path, (unsigned long)(pos + k), (unsigned long)len);
            CloseHandle(h);

            return;
        }

        hh = fnv(hh, rbuf, n);
        pos += n;
    }

    CloseHandle(h);

    if (!data && hh != hash)
        sfail("%ls: differs from what the file held when the snapshot was taken", path);
}

// Some of the files stay small: Btrfs keeps up to 2 KiB within its metadata.
static uint32_t smax(uint32_t i) {
    return i % 3 ? SMAX : 3 * SECTOR;
}

static void sop(swriter* w) {
    uint32_t op = below(&w->rng, 100), i = below(&w->rng, SFILES);
    uint32_t max = smax(i);
    sfile* f = &w->f[i];
    wchar_t path[MAX_PATH], tmp[MAX_PATH];
    HANDLE h;

    spath(path, ssub, w->id, i, L"bin");

    if ((op < 35 && !sdo('w')) || (op >= 35 && op < 45 && !sdo('t')) || (op >= 45 && op < 55 && !sdo('r')) ||
        (op >= 55 && op < 60 && !sdo('d')) || (op >= 60 && op < 75 && !sdo('c')) || (op >= 75 && op < 95 && !sdo('v')) ||
        (op >= 95 && !sdo('f')))
        return;

    if (op < 35) { // a write; one in five unbuffered (aligned: the file's size ends up at the write's end, if past it)
        bool direct = sdo('u') && below(&w->rng, 5) == 0;
        uint32_t past = max == SMAX ? 64 << 10 : SECTOR; // (how far behind the end it may start)
        uint32_t lim = (f->len < max - past ? f->len : max - past) + past;
        uint32_t n = 1 + below(&w->rng, max == SMAX ? 256 << 10 : 2 * SECTOR), off = below(&w->rng, lim);

        if (direct) {
            off &= ~(SECTOR - 1);
            n = (n + SECTOR - 1) & ~(SECTOR - 1);
        }

        if (off + n > max)
            n = max - off;

        h = sopen(path, GENERIC_READ | GENERIC_WRITE, OPEN_ALWAYS, direct ? FILE_FLAG_NO_BUFFERING : 0);

        if (h == INVALID_HANDLE_VALUE) {
            sfail("%ls: open for a write", path);

            return;
        }

        randbytes(&w->rng, w->buf, n);

        if (!swrite_at(h, off, w->buf, n)) {
            sfail("%ls: write of %lu at %lu%s", path, (unsigned long)n, (unsigned long)off, direct ? " (unbuffered)" : "");
        } else {
            memcpy(f->data + off, w->buf, n);

            if (off + n > f->len)
                f->len = off + n;

            f->exists = true;
        }

        CloseHandle(h);
    } else if (op < 45) { // truncate or extend
        uint32_t len = below(&w->rng, max + 1);
        h = sopen(path, GENERIC_WRITE, OPEN_ALWAYS, 0);

        if (h == INVALID_HANDLE_VALUE || !sset_size(h, len)) {
            sfail("%ls: set the size to %lu", path, (unsigned long)len);
        } else {
            model_resize(f, len);

            f->exists = true;
        }

        if (h != INVALID_HANDLE_VALUE)
            CloseHandle(h);
    } else if (op < 55) { // replace: a new file renamed over it
        uint32_t len = below(&w->rng, max < 1u << 20 ? max : 1u << 20);

        spath(tmp, ssub, w->id, i, L"tmp");

        h = sopen(tmp, GENERIC_WRITE, CREATE_ALWAYS, 0);

        randbytes(&w->rng, w->buf, len);

        if (h == INVALID_HANDLE_VALUE || !swrite_at(h, 0, w->buf, len)) {
            sfail("%ls: write", tmp);

            if (h != INVALID_HANDLE_VALUE)
                CloseHandle(h);

            return;
        }

        CloseHandle(h);

        if (!MoveFileExW(tmp, path, MOVEFILE_REPLACE_EXISTING)) {
            sfail("%ls: rename over %ls", tmp, path);

            return;
        }

        model_resize(f, 0);
        memcpy(f->data, w->buf, len);

        f->len = len;
        f->exists = true;
    } else if (op < 60) { // delete
        if (!DeleteFileW(path)) {
            if (f->exists || GetLastError() != ERROR_FILE_NOT_FOUND)
                sfail("%ls: delete", path);

            return;
        }

        model_resize(f, 0);

        f->exists = false;
    } else if (op < 75) { // a range of another of its files, cloned (FSCTL_DUPLICATE_EXTENTS_TO_FILE)
        struct { HANDLE file; LARGE_INTEGER from, to, count; } d;
        uint32_t j = below(&w->rng, SFILES), slen, soff, cnt, doff, len;
        sfile* g = &w->f[j];
        wchar_t src[MAX_PATH];
        DWORD ret;

        slen = (g->len + SECTOR - 1) & ~(SECTOR - 1); // (zeros follow the data in its last sector)

        if (j == i || !g->exists || slen == 0)
            return;

        soff = below(&w->rng, slen / SECTOR) * SECTOR;
        cnt = (1 + below(&w->rng, (slen - soff) / SECTOR)) * SECTOR;

        if (cnt > max)
            cnt = max;

        doff = below(&w->rng, (max - cnt) / SECTOR + 1) * SECTOR;
        // how far the target has to go: to the end of the range, or as CopyFile does, only to that of the data
        len = doff + cnt;

        if (soff + cnt > g->len && below(&w->rng, 2))
            len -= soff + cnt - g->len;

        spath(src, ssub, w->id, j, L"bin");

        h = sopen(path, GENERIC_READ | GENERIC_WRITE, OPEN_ALWAYS, 0);
        d.file = sopen(src, GENERIC_READ, OPEN_EXISTING, 0);

        if (h == INVALID_HANDLE_VALUE || d.file == INVALID_HANDLE_VALUE) {
            sfail("%ls, %ls: open for a clone", path, src);
        } else if (len > f->len && !sset_size(h, len)) {
            sfail("%ls: extend for a clone", path);
        } else {
            if (len > f->len)
                f->len = len;

            f->exists = true;
            d.from.QuadPart = soff;
            d.to.QuadPart = doff;
            d.count.QuadPart = cnt;

            if (!DeviceIoControl(h, CTL_CODE(FILE_DEVICE_FILE_SYSTEM, 209, METHOD_BUFFERED, FILE_WRITE_DATA), &d, sizeof(d), NULL, 0, &ret, NULL))
                sfail("%ls: clone %lu bytes at %lu of %ls to %lu", path, (unsigned long)cnt, (unsigned long)soff, src, (unsigned long)doff);
            else
                memcpy(f->data + doff, g->data + soff, f->len - doff < cnt ? f->len - doff : cnt);
        }

        if (h != INVALID_HANDLE_VALUE)
            CloseHandle(h);

        if (d.file != INVALID_HANDLE_VALUE)
            CloseHandle(d.file);
    } else if (op < 95) { // read it back
        sverify(w->id, i, ssub, f->exists, f->len, f->data, 0, w->rbuf);

        w->reads++;
    } else { // flush
        h = sopen(path, GENERIC_WRITE, OPEN_EXISTING, 0);

        if (h != INVALID_HANDLE_VALUE) {
            if (!FlushFileBuffers(h))
                sfail("%ls: flush", path);

            CloseHandle(h);
        } else if (f->exists)
            sfail("%ls: open for a flush", path);
    }
}

static DWORD WINAPI swriter_thread(void* p) {
    swriter* w = p;

    while (!sstop) {
        AcquireSRWLockShared(&slock);
        sop(w);
        ReleaseSRWLockShared(&slock);

        w->ops++;
    }

    return 0;
}

static void snap_name(wchar_t* out, int k) {
    swprintf(out, MAX_PATH, L"%ls\\s%d", ssnapdir, k);
}

static void snap_take(void) {
    ssnap* s = &snaps[nsnaps];
    wchar_t name[16];
    size_t len;
    btrfs_create_snapshot* b;
    HANDLE dir, sub;
    NTSTATUS st;

    swprintf(name, 16, L"s%d", nsnaps);

    len = offsetof(btrfs_create_snapshot, name) + wcslen(name) * sizeof(WCHAR);
    b = calloc(1, len + sizeof(WCHAR));
    dir = sopen(ssnapdir, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    sub = sopen(ssub, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    if (dir == INVALID_HANDLE_VALUE || sub == INVALID_HANDLE_VALUE) {
        sfail("open for a snapshot");

        return;
    }

    b->subvol = sub;
    b->namelen = (uint16_t)(wcslen(name) * sizeof(WCHAR));

    memcpy(b->name, name, b->namelen);

    // no writer is in the middle of something: the snapshot has to hold what the model does
    AcquireSRWLockExclusive(&slock);

    for (int w = 0; w < SWRITERS; w++)
        for (int i = 0; i < SFILES; i++) {
            s->exists[w][i] = sw[w].f[i].exists;
            s->len[w][i] = sw[w].f[i].len;
            s->hash[w][i] = fnv(FNV_START, sw[w].f[i].data, sw[w].f[i].len);
        }

    st = ctl(dir, FSCTL_BTRFS_CREATE_SNAPSHOT, b, (ULONG)len, NULL, 0);

    ReleaseSRWLockExclusive(&slock);

    if (st < 0)
        sfail("snapshot %d: %08lx", nsnaps, (unsigned long)st);
    else
        s->state = 1;

    nsnaps++;

    CloseHandle(dir);
    CloseHandle(sub);
    free(b);
}

static void snap_check(int k) {
    wchar_t dir[MAX_PATH];

    snap_name(dir, k);

    for (int w = 0; w < SWRITERS; w++)
        for (int i = 0; i < SFILES; i++)
            sverify(w, i, dir, snaps[k].exists[w][i], snaps[k].len[w][i], NULL, snaps[k].hash[w][i], scheckbuf);

    snaps[k].state = 2;
    schecked++;
}

static void snap_delete(int k) {
    wchar_t dir[MAX_PATH], path[MAX_PATH];

    snap_name(dir, k);

    for (int w = 0; w < SWRITERS; w++)
        for (int i = 0; i < SFILES; i++) {
            spath(path, dir, w, i, L"bin");

            if (!DeleteFileW(path) && GetLastError() != ERROR_FILE_NOT_FOUND)
                sfail("%ls: delete", path);
        }

    if (!RemoveDirectoryW(dir))
        sfail("%ls: delete the snapshot", dir);

    snaps[k].state = 3;
    sdeleted++;
}

static int cmd_stress(const wchar_t* sub, const wchar_t* snapdir, uint64_t seed, const wchar_t* secs, const wchar_t* which) {
    HANDLE th[SWRITERS];
    ULONGLONG start = GetTickCount64(), end = start + (ULONGLONG)_wtoi(secs) * 1000, half = start + (ULONGLONG)_wtoi(secs) * 500;
    uint64_t pauses = seed + 1;
    bool balanced = false;
    unsigned long ops = 0, reads = 0;
    wchar_t letter[2] = { sub[0], 0 };

    ssub = sub;
    ssnapdir = snapdir;

    if (which)
        sops = which;

    scheckbuf = malloc(RBUF);

    for (int w = 0; w < SWRITERS; w++) {
        sw[w].id = w;
        sw[w].rng = (0x9E3779B97F4A7C15ULL * (uint64_t)(w + 1)) ^ (seed + 1);
        sw[w].buf = VirtualAlloc(NULL, SMAX, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
        sw[w].rbuf = malloc(RBUF);

        if (!sw[w].buf || !sw[w].rbuf || !scheckbuf)
            die("memory");

        for (int i = 0; i < SFILES; i++)
            if (!(sw[w].f[i].data = VirtualAlloc(NULL, SMAX, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE)))
                die("memory");
    }

    for (int w = 0; w < SWRITERS; w++)
        th[w] = CreateThread(NULL, 0, swriter_thread, &sw[w], 0, NULL);

    while (!sstop && GetTickCount64() < end && nsnaps < SSNAPS) {
        Sleep(1500 + (DWORD)(rnd(&pauses) % 1500));

        if (sdo('k')) {
            // snapshots that are kept hold all the old data: past 70 % used the volume would fill
            // up before the time is up (seen: ERROR_DISK_FULL), and that isn't what's tested here
            wchar_t root[4] = { sub[0], L':', L'\\', 0 };
            ULARGE_INTEGER avail, total;

            if (GetDiskFreeSpaceExW(root, &avail, &total, NULL) && avail.QuadPart < total.QuadPart / 10 * 3)
                continue;
        }

        if (!sdo('s')) {
            if (!balanced && sdo('b') && GetTickCount64() >= half) {
                balanced = true;

                balance(letter, NULL);
            }

            continue;
        }

        snap_take();

        // the snapshot before the last is checked; every other one that was checked goes
        if (!sstop && nsnaps >= 2 && snaps[nsnaps - 2].state == 1)
            snap_check(nsnaps - 2);

        if (!sstop && !sdo('k') && nsnaps >= 3 && (nsnaps % 2) && snaps[nsnaps - 3].state == 2)
            snap_delete(nsnaps - 3);

        if (!sstop && !balanced && sdo('b') && GetTickCount64() >= half) {
            balanced = true;

            balance(letter, NULL); // (while the writers go on)
        }
    }

    InterlockedExchange(&sstop, 1);
    WaitForMultipleObjects(SWRITERS, th, TRUE, INFINITE);

    if (sfailed)
        return 2;

    // at the end: every file, and every snapshot not checked yet
    for (int w = 0; w < SWRITERS; w++) {
        for (int i = 0; i < SFILES; i++)
            sverify(w, i, ssub, sw[w].f[i].exists, sw[w].f[i].len, sw[w].f[i].data, 0, sw[w].rbuf);

        ops += sw[w].ops;
        reads += sw[w].reads;
    }

    for (int k = 0; k < nsnaps; k++)
        if (snaps[k].state == 1)
            snap_check(k);

    if (sfailed)
        return 2;

    printf("STRESS ops=%lu reads=%lu snapshots=%d checked=%lu deleted=%lu balanced=%d\nSTRESS_OK\n", ops, reads, nsnaps,
           schecked, sdeleted, balanced);

    return 0;
}

// ---- several writers at "disk full" (B10) ----

#define FWRITERS 4
#define FCHUNK (1u << 20)
#define FPERFILE 48

typedef struct {
    int id, round;
    int nfiles;
    uint32_t chunks[512];       // chunks written to each file
    DWORD err;
    uint8_t* buf;
    uint8_t* rbuf;
} fwriter;

static const wchar_t* fdir;
static bool fhalf; // half of every chunk zeros: it compresses, so a compressed file stays compressed
static fwriter fw[FWRITERS];

static void fpath(wchar_t* out, int w, int f) {
    swprintf(out, MAX_PATH, L"%ls\\f%d_%d.bin", fdir, w, f);
}

static void fchunk(uint8_t* p, int w, int f, uint32_t c) {
    uint64_t s = 0x9E3779B97F4A7C15ULL ^ ((uint64_t)w << 48) ^ ((uint64_t)f << 32) ^ c;

    rnd(&s);

    if (fhalf) {
        memset(p, 0, FCHUNK / 2);
        randbytes(&s, p + FCHUNK / 2, FCHUNK / 2);
    } else
        randbytes(&s, p, FCHUNK);
}

static DWORD WINAPI fwriter_thread(void* p) {
    fwriter* w = p;
    wchar_t path[MAX_PATH];

    for (;;) {
        int f = w->nfiles;
        HANDLE h;

        if (f >= 512)
            return 0;

        fpath(path, w->id, f);

        h = sopen(path, GENERIC_WRITE, CREATE_NEW, 0);

        if (h == INVALID_HANDLE_VALUE) {
            w->err = GetLastError();

            return 0;
        }

        w->nfiles++;
        w->chunks[f] = 0;

        for (uint32_t c = 0; c < FPERFILE; c++) {
            DWORD done;

            fchunk(w->buf, w->id, f, c);

            if (!WriteFile(h, w->buf, FCHUNK, &done, NULL) || done != FCHUNK) {
                w->err = GetLastError();

                break;
            }

            w->chunks[f]++;
        }

        if (w->err) {
            // what was written must be kept: the flush may not fail now
            if (!FlushFileBuffers(h)) {
                DWORD e = GetLastError();
                LONG (WINAPI *last_nt)(void) = (LONG (WINAPI *)(void))(void*)GetProcAddress(GetModuleHandleW(L"ntdll.dll"), "RtlGetLastNtStatus");

                fprintf(stderr, "FULLSTRESS FAIL: %ls: flush after the volume was full: error %lu (%08lx)\n", path, e, last_nt ? (unsigned long)last_nt() : 0UL);

                w->err = 1;
            }

            CloseHandle(h);

            return 0;
        }

        CloseHandle(h);
    }
}

static bool fverify(fwriter* w, int f) {
    wchar_t path[MAX_PATH];
    HANDLE h;
    LARGE_INTEGER size;
    DWORD got;

    if (w->chunks[f] == (uint32_t)-1)
        return true; // deleted

    fpath(path, w->id, f);

    h = sopen(path, GENERIC_READ, OPEN_EXISTING, 0);

    if (h == INVALID_HANDLE_VALUE || !GetFileSizeEx(h, &size)) {
        fprintf(stderr, "FULLSTRESS FAIL: %ls: can't open: error %lu\n", path, GetLastError());

        return false;
    }

    // a write that failed may have left part of itself
    if ((uint64_t)size.QuadPart < (uint64_t)w->chunks[f] * FCHUNK || (uint64_t)size.QuadPart > (uint64_t)(w->chunks[f] + 1) * FCHUNK) {
        fprintf(stderr, "FULLSTRESS FAIL: %ls: %lld bytes, %lu MiB written\n", path, (long long)size.QuadPart, (unsigned long)w->chunks[f]);
        CloseHandle(h);

        return false;
    }

    for (uint32_t c = 0; c < w->chunks[f]; c++) {
        fchunk(w->buf, w->id, f, c);

        if (!sread_at(h, (uint64_t)c * FCHUNK, w->rbuf, FCHUNK, &got) || got != FCHUNK || memcmp(w->buf, w->rbuf, FCHUNK)) {
            DWORD e = GetLastError();
            uint32_t first = FCHUNK, last = 0, zeros = 0;

            for (uint32_t i = 0; i < FCHUNK; i++) {
                if (w->rbuf[i] != w->buf[i]) {
                    if (first == FCHUNK)
                        first = i;

                    last = i;
                    zeros += !w->rbuf[i];
                }
            }

            fprintf(stderr, "FULLSTRESS FAIL: %ls: MiB %lu of %lu differs (error %lu, got %lu): bytes %lu-%lu, %lu of them zeros\n", path,
                    (unsigned long)c, (unsigned long)w->chunks[f], e, (unsigned long)got, (unsigned long)first, (unsigned long)last, (unsigned long)zeros);

            CloseHandle(h);

            return false;
        }
    }

    CloseHandle(h);

    return true;
}

static int cmd_fullstress(const wchar_t* dir, bool half) {
    HANDLE th[FWRITERS];
    unsigned long long total[2] = { 0, 0 };

    fdir = dir;
    fhalf = half;

    for (int w = 0; w < FWRITERS; w++) {
        fw[w].id = w;
        fw[w].buf = malloc(FCHUNK);
        fw[w].rbuf = malloc(FCHUNK);
    }

    for (int round = 0; round < 2; round++) {
        for (int w = 0; w < FWRITERS; w++) {
            fw[w].err = 0;
            th[w] = CreateThread(NULL, 0, fwriter_thread, &fw[w], 0, NULL);
        }

        WaitForMultipleObjects(FWRITERS, th, TRUE, INFINITE);

        for (int w = 0; w < FWRITERS; w++) {
            CloseHandle(th[w]);

            if (fw[w].err != ERROR_DISK_FULL) {
                fprintf(stderr, "FULLSTRESS FAIL: round %d, writer %d stopped with error %lu, not \"disk full\"\n", round + 1, w, fw[w].err);

                return 2;
            }

            for (int f = 0; f < fw[w].nfiles; f++) {
                if (!fverify(&fw[w], f))
                    return 2;

                if (fw[w].chunks[f] != (uint32_t)-1)
                    total[round] += fw[w].chunks[f];
            }
        }

        printf("FULLSTRESS round %d: %llu MiB held\n", round + 1, total[round]);

        if (round == 0) // every other file goes
            for (int w = 0; w < FWRITERS; w++)
                for (int f = 0; f < fw[w].nfiles; f += 2) {
                    wchar_t path[MAX_PATH];

                    fpath(path, w, f);

                    if (!DeleteFileW(path)) {
                        fprintf(stderr, "FULLSTRESS FAIL: %ls: delete: error %lu\n", path, GetLastError());

                        return 2;
                    }

                    fw[w].chunks[f] = (uint32_t)-1;
                }
    }

    printf("FULLSTRESS_OK\n");

    return 0;
}

typedef struct {
    ULONG Tag, PagedAllocs, PagedFrees;
    SIZE_T PagedUsed;
    ULONG NonPagedAllocs, NonPagedFrees;
    SIZE_T NonPagedUsed;
} pool_tag;

// how many pieces of nonpaged memory WinBtrfs has
static LONG nonpaged_pieces(void) {
    ULONG size = 1 << 20;
    ULONG* buf = malloc(size);
    LONG pieces = -1;

    while (buf && NtQuerySystemInformation((SYSTEM_INFORMATION_CLASS)22, buf, size, NULL) == STATUS_INFO_LENGTH_MISMATCH)
        buf = realloc(buf, size *= 2);

    if (!buf)
        die("asking for the pool's tags");

    for (ULONG i = 0; i < buf[0]; i++) {
        const pool_tag* t = (const pool_tag*)(buf + 2) + i;

        if (t->Tag == 0x7442484D)      // ALLOC_TAG in btrfs_drv.h
            pieces = (LONG)(t->NonPagedAllocs - t->NonPagedFrees);
    }

    free(buf);

    if (pieces < 0)
        die("finding WinBtrfs' tag");

    return pieces;
}

static int cmd_reread(const wchar_t* path, int times) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING,
                           FILE_FLAG_NO_BUFFERING, NULL);

    uint8_t* buf = VirtualAlloc(NULL, 1 << 20, MEM_COMMIT, PAGE_READWRITE);
    LONG before = 0, after;
    int extents = 0;

    if (h == INVALID_HANDLE_VALUE || !buf)
        die("opening the file");

    for (int i = -1; i < times; i++) {      // once before the count, for what is made once
        LARGE_INTEGER start = { .QuadPart = 0 };
        DWORD n;

        if (!i)
            before = nonpaged_pieces();

        if (!SetFilePointerEx(h, start, NULL, FILE_BEGIN))
            die("going back");

        do {
            if (!ReadFile(h, buf, 1 << 20, &n, NULL))
                die("reading");

            extents += n >> 17;
        } while (n == 1 << 20);
    }

    after = nonpaged_pieces();

    printf("REREAD allocations=%ld to %ld, about %d extents read\n", before, after, extents);

    if (after - before > extents / 4) {
        printf("FAIL the driver's nonpaged memory grows\n");

        return 1;
    }

    printf("REREAD_OK\n");

    return 0;
}

static int cmd_inode(const wchar_t* path, const wchar_t* mode, const wchar_t* uid, const wchar_t* gid) {
    HANDLE h = open_path(path, FILE_WRITE_ATTRIBUTES | WRITE_DAC | WRITE_OWNER | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_set_inode_info s = { 0 };

    s.mode = wcstoul(mode, NULL, 8);
    s.uid = wcstoul(uid, NULL, 10);
    s.gid = wcstoul(gid, NULL, 10);
    s.mode_changed = s.uid_changed = s.gid_changed = TRUE;

    check(ctl(h, FSCTL_BTRFS_SET_INODE_INFO, &s, sizeof(s), NULL, 0), "FSCTL_BTRFS_SET_INODE_INFO");
    printf("INODE_OK\n");

    return 0;
}

static int cmd_stream(const wchar_t* path, const wchar_t* name, const wchar_t* value) {
    wchar_t full[400];
    DWORD n;

    swprintf(full, 400, L"%ls:%ls", path, name);

    if (value) {
        HANDLE h = open_path(full, GENERIC_WRITE, OPEN_ALWAYS);

        if (!SetEndOfFile(h) || !WriteFile(h, value, (DWORD)(wcslen(value) * sizeof(WCHAR)), &n, NULL) || !CloseHandle(h))
            die("writing the stream");
    } else if (!DeleteFileW(full))
        die("deleting the stream");

    printf("STREAM_OK\n");

    return 0;
}

static NTSTATUS make_node(HANDLE dir, const wchar_t* name, wchar_t type, uint32_t major, uint32_t minor) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_mknod, name) + n;
    btrfs_mknod* b = calloc(1, len + sizeof(WCHAR));
    NTSTATUS status;

    // BTRFS_FT_REG_FILE, ...
    b->type = type == L'f' ? 1 : type == L'd' ? 2 : type == L'c' ? 3 : type == L'b' ? 4 : type == L'p' ? 5 : 6;
    b->rdev = (minor & 0xFF) | (major & 0xFFF) << 8 | (uint64_t)(minor & ~0xFFu) << 12 | (uint64_t)(major & ~0xFFFu) << 32;
    b->namelen = (uint16_t)n;

    memcpy(b->name, name, n);

    status = ctl(dir, FSCTL_BTRFS_MKNOD, b, (ULONG)len, NULL, 0);

    free(b);

    return status;
}

static int cmd_mknod(const wchar_t* dir, const wchar_t* name, wchar_t type, uint32_t major, uint32_t minor) {
    HANDLE h = open_path(dir, FILE_ADD_FILE | FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    check(make_node(h, name, type, major, minor), "FSCTL_BTRFS_MKNOD");
    printf("MKNOD_OK\n");

    return 0;
}

static const wchar_t* churn_dir;
static volatile LONG churn_stop;

// small files made and deleted, and flushed: the trees change under a send all the time
static DWORD WINAPI churn_thread(void* p) {
    (void)p;

    for (unsigned i = 0; !churn_stop; i++) {
        wchar_t path[300];
        char data[3000];
        DWORD n;
        HANDLE h;

        swprintf(path, 300, L"%ls\\churn%u", churn_dir, i % 50);
        memset(data, 'a' + i % 26, sizeof(data));

        h = CreateFileW(path, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, 0, NULL);

        if (h == INVALID_HANDLE_VALUE || !WriteFile(h, data, sizeof(data), &n, NULL) || (i % 10 == 0 && !FlushFileBuffers(h)))
            die("writing beside the send");

        CloseHandle(h);
        swprintf(path, 300, L"%ls\\churn%u", churn_dir, (i * 7 + 25) % 50);
        DeleteFileW(path);
    }

    return 0;
}

static NTSTATUS start_send(HANDLE h, int others, wchar_t** paths) {
    size_t len = offsetof(btrfs_send_subvol, clones) + (others ? others : 1) * sizeof(HANDLE);
    btrfs_send_subvol* b = calloc(1, len);
    NTSTATUS status;

    // the first of the others is the parent
    for (int i = 0; i < others; i++) {
        HANDLE o = !wcscmp(paths[i], L"-") ? NULL : open_path(paths[i], FILE_READ_ATTRIBUTES, OPEN_EXISTING);

        if (!i)
            b->parent = o;
        else
            b->clones[b->num_clones++] = o;
    }

    status = ctl(h, FSCTL_BTRFS_SEND_SUBVOL, b, (ULONG)len, NULL, 0);

    if (b->parent)
        CloseHandle(b->parent);

    for (ULONG i = 0; i < b->num_clones; i++)
        CloseHandle(b->clones[i]);

    free(b);

    return status;
}

static NTSTATUS read_send(HANDLE h, void* buf, ULONG len, ULONG* got) {
    IO_STATUS_BLOCK iosb = { 0 };
    NTSTATUS status = NtFsControlFile(h, NULL, NULL, NULL, &iosb, FSCTL_BTRFS_READ_SEND_BUFFER, NULL, 0, buf, len);

    *got = (ULONG)iosb.Information;

    return status;
}

static int cmd_send(const wchar_t* stream, const wchar_t* dir, const wchar_t* subvol, int others, wchar_t** paths) {
    static const char magic[17] = "btrfs-stream\0\1\0\0"; // and the version, 1
    static const uint8_t end[10] = { 0, 0, 0, 0, 21, 0, 0x50, 0x6c, 0xc9, 0x9d };
    const ULONG size = 256 << 10;           // a fourth of what the driver gathers: it waits often
    uint8_t* buf = malloc(size);
    uint64_t total = 0;
    unsigned reads = 0;
    HANDLE h, f, t;
    NTSTATUS status;
    ULONG n;
    DWORD w;

    enable_manage_volume();

    h = open_path(subvol, FILE_READ_ATTRIBUTES, OPEN_EXISTING);
    f = open_path(stream, GENERIC_WRITE, CREATE_ALWAYS);

    if (!WriteFile(f, magic, sizeof(magic), &w, NULL))
        die("writing the stream");

    churn_dir = dir;
    t = CreateThread(NULL, 0, churn_thread, NULL, 0, NULL);

    check(start_send(h, others, paths), "FSCTL_BTRFS_SEND_SUBVOL");

    while ((status = read_send(h, buf, size, &n)) >= 0) {
        if (n > size || !WriteFile(f, buf, n, &w, NULL))
            die("writing the stream");

        total += n;
        reads++;
    }

    churn_stop = 1;

    WaitForSingleObject(t, INFINITE);

    if (status != STATUS_END_OF_FILE)
        check(status, "FSCTL_BTRFS_READ_SEND_BUFFER");

    if (!WriteFile(f, end, sizeof(end), &w, NULL) || !CloseHandle(f))
        die("writing the stream");

    printf("SEND bytes=%llu reads=%u\nSEND_OK\n", (unsigned long long)total, reads);

    return 0;
}

static int cmd_senddismount(const wchar_t* letter, const wchar_t* subvol) {
    uint8_t* buf = malloc(1 << 20);
    HANDLE h, v;
    wchar_t path[8];
    NTSTATUS status, again;
    ULONG n;
    DWORD ret;

    enable_manage_volume();

    h = open_path(subvol, FILE_READ_ATTRIBUTES, OPEN_EXISTING);

    check(start_send(h, 0, NULL), "FSCTL_BTRFS_SEND_SUBVOL");
    check(read_send(h, buf, 5000, &n), "FSCTL_BTRFS_READ_SEND_BUFFER"); // (the driver has more, and waits)

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    v = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (v == INVALID_HANDLE_VALUE || !DeviceIoControl(v, FSCTL_DISMOUNT_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
        die("dismounting");

    CloseHandle(v);

    // h keeps the old volume
    status = read_send(h, buf, 1 << 20, &n);
    again = start_send(h, 0, NULL);

    printf("SENDDISMOUNT read=%08lx start=%08lx\n", (unsigned long)status, (unsigned long)again);

    if (status >= 0 || status == STATUS_END_OF_FILE) {
        printf("FAIL the send goes on after the dismount, or looks complete\n");

        return 1;
    }

    if (again >= 0) {
        printf("FAIL a send starts on the dismounted volume\n");

        return 1;
    }

    CloseHandle(h);
    printf("SENDDISMOUNT_OK\n");

    return 0;
}

static int cmd_sendcancel(const wchar_t* subvol, int times) {
    uint8_t* buf = malloc(1 << 20);
    LONG before = 0, after;

    enable_manage_volume();

    for (int i = -3; i < times; i++) {      // a few before the count, for what is made once
        HANDLE h = open_path(subvol, FILE_READ_ATTRIBUTES, OPEN_EXISTING);
        ULONG n;

        if (!i)
            before = nonpaged_pieces();

        check(start_send(h, 0, NULL), "FSCTL_BTRFS_SEND_SUBVOL");

        if (start_send(h, 0, NULL) != STATUS_DEVICE_NOT_READY) {
            printf("FAIL a second send with the same handle isn't refused\n");

            return 1;
        }

        if (SetFileAttributesW(subvol, FILE_ATTRIBUTE_NORMAL)) {
            printf("FAIL the subvolume was made writable while it was sent\n");

            return 1;
        }

        // closed at once; in the middle of what the driver has gathered; when it's going on
        if (i % 3 == 1)
            check(read_send(h, buf, 5000, &n), "FSCTL_BTRFS_READ_SEND_BUFFER");
        else if (i % 3 == 2)
            check(read_send(h, buf, 1 << 20, &n), "FSCTL_BTRFS_READ_SEND_BUFFER");

        CloseHandle(h);
    }

    after = nonpaged_pieces();

    printf("SENDCANCEL allocations=%ld to %ld\n", before, after);

    if (after - before > times / 2) {
        printf("FAIL the driver's nonpaged memory grows\n");

        return 1;
    }

    if (!SetFileAttributesW(subvol, FILE_ATTRIBUTE_NORMAL))
        die("making the subvolume writable after the sends");

    printf("SENDCANCEL_OK\n");

    return 0;
}

// ---- a subvolume deleted while its files are open or mapped (test B19) ----

#define DEL_FILE (8u << 20)

// writes out all of the volume, and commits
static void commit(const wchar_t* letter) {
    wchar_t path[8];
    HANDLE h;

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE || !FlushFileBuffers(h))
        die("flushing the volume");

    CloseHandle(h);
}

// as DeleteFile does it: the name goes at once, although others have the file open
static void posix_delete(const wchar_t* path) {
    DWORD flags = 0x13; // FILE_DISPOSITION_DELETE, _POSIX_SEMANTICS and _IGNORE_READONLY_ATTRIBUTE
    HANDLE h = open_path(path, DELETE | SYNCHRONIZE, OPEN_EXISTING);

    if (!SetFileInformationByHandle(h, 21, &flags, sizeof(flags))) // FileDispositionInfoEx
        die("deleting");

    CloseHandle(h);

    if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES) {
        fprintf(stderr, "FAIL %ls is still there after it was deleted\n", path);
        exit(2);
    }
}

// a file whose data has its place on the disk already, although nothing is committed
static void make_file(const wchar_t* path, unsigned seed) {
    uint8_t* buf = VirtualAlloc(NULL, DEL_FILE, MEM_COMMIT, PAGE_READWRITE);
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);
    DWORD n;

    fcomp_fill(buf, DEL_FILE, seed, true);

    if (h == INVALID_HANDLE_VALUE || !WriteFile(h, buf, DEL_FILE, &n, NULL) || n != DEL_FILE)
        die("making a file");

    CloseHandle(h);
    VirtualFree(buf, 0, MEM_RELEASE);
}

static NTSTATUS snapshot_by_handle(HANDLE dir, HANDLE subvol, const wchar_t* name) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_create_snapshot, name) + n;
    btrfs_create_snapshot* b = calloc(1, len + sizeof(WCHAR));
    NTSTATUS status;

    b->subvol = subvol;
    b->namelen = (uint16_t)n;

    memcpy(b->name, name, n);

    status = ctl(dir, FSCTL_BTRFS_CREATE_SNAPSHOT, b, (ULONG)len, NULL, 0);

    free(b);

    return status;
}

static NTSTATUS send_by_handle(HANDLE subvol, HANDLE parent, HANDLE clone) {
    btrfs_send_subvol b = { 0 };

    b.parent = parent;
    b.num_clones = clone != NULL;
    b.clones[0] = clone;

    return ctl(subvol, FSCTL_BTRFS_SEND_SUBVOL, &b, sizeof(b), NULL, 0);
}

static NTSTATUS received_by_handle(HANDLE subvol) {
    btrfs_received_subvol b = { .generation = 7 };

    memset(b.uuid, 0x5A, sizeof(b.uuid));

    return ctl(subvol, FSCTL_BTRFS_RECEIVED_SUBVOL, &b, sizeof(b), NULL, 0);
}

static void refused(NTSTATUS status, const char* what, const char* when) {
    if (status != STATUS_FILE_DELETED && status != STATUS_ACCESS_DENIED) {
        fprintf(stderr, "FAIL %s, %s: %08lx\n", what, when, (unsigned long)status);
        exit(2);
    }
}

// Whether these work is up to the driver; the volume has to survive them. (A view that can't be read any more raises
// an exception here, but not in WriteProcessMemory.) Flushing the file commits.
static void use_old_handles(HANDLE file, HANDLE dir, uint8_t* view, bool flush) {
    static uint8_t data[3 * SECTOR_ + 5];
    LARGE_INTEGER at = { .QuadPart = 2 * 1000 * 1000 + 1 };
    FILETIME t = { 0, 0x01D00000 };
    SIZE_T done;
    DWORD n;

    memset(data, 'x', sizeof(data));
    SetFilePointerEx(file, at, NULL, FILE_BEGIN);
    WriteFile(file, data, sizeof(data), &n, NULL);
    SetFilePointer(file, 0, NULL, FILE_END);
    WriteFile(file, data, sizeof(data), &n, NULL);

    if (flush)
        FlushFileBuffers(file);

    SetFilePointer(file, 0, NULL, FILE_BEGIN);
    ReadFile(file, data, SECTOR_, &n, NULL);
    SetFileTime(file, &t, &t, &t);
    SetFileTime(dir, &t, &t, &t);

    for (uint32_t off = 0; off < DEL_FILE; off += DEL_FILE / 16)
        WriteProcessMemory(GetCurrentProcess(), view + off, data, SECTOR_, &done);

    FlushViewOfFile(view, 0);
}

static void still_writable(const wchar_t* letter) {
    wchar_t path[40];
    char out[] = "the volume still works", in[sizeof(out)];
    HANDLE h;
    DWORD n;

    swprintf(path, 40, L"%lc:\\still writable.txt", letter[0]);

    h = open_path(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);

    if (!WriteFile(h, out, sizeof(out), &n, NULL) || !FlushFileBuffers(h))
        die("writing a file afterwards");

    SetFilePointer(h, 0, NULL, FILE_BEGIN);

    if (!ReadFile(h, in, sizeof(in), &n, NULL) || n != sizeof(in) || memcmp(in, out, sizeof(in)))
        die("reading a file afterwards");

    CloseHandle(h);

    if (!DeleteFileW(path))
        die("deleting a file afterwards");
}

static void delsubvol_round(const wchar_t* letter, bool committed, bool requests, unsigned seed) {
    const DWORD dir_access = FILE_LIST_DIRECTORY | FILE_TRAVERSE | FILE_ADD_FILE | FILE_ADD_SUBDIRECTORY | FILE_READ_ATTRIBUTES |
                             FILE_WRITE_ATTRIBUTES | SYNCHRONIZE;

    wchar_t root[8], subvol[24], open[40], mapped[40], folder[24], keep[24];
    HANDLE hroot, hdir, hopen, hkeep, h, m;
    uint8_t* view;

    swprintf(root, 8, L"%lc:\\", letter[0]);
    swprintf(subvol, 24, L"%lc:\\gone", letter[0]);
    swprintf(open, 40, L"%ls\\open.bin", subvol);
    swprintf(mapped, 40, L"%ls\\mapped.bin", subvol);
    swprintf(folder, 24, L"%lc:\\folder", letter[0]);
    swprintf(keep, 24, L"%lc:\\keep", letter[0]);

    commit(letter); // (what follows is one transaction, unless the driver's own commit comes in between)
    make_subvol(root, L"gone");
    make_file(open, seed);
    make_file(mapped, seed + 1);

    if (committed)
        commit(letter);

    hroot = open_path(root, dir_access, OPEN_EXISTING);
    hkeep = open_path(keep, FILE_TRAVERSE | FILE_READ_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    hdir = open_path(subvol, dir_access, OPEN_EXISTING);
    hopen = open_path(open, GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING);
    h = open_path(mapped, GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING);
    m = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    view = m ? MapViewOfFile(m, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view)
        die("mapping a file");

    CloseHandle(m);
    CloseHandle(h); // (the view alone keeps the file)

    posix_delete(open);
    posix_delete(mapped);
    use_old_handles(hopen, hdir, view, false); // deleted, with its subvolume still there
    posix_delete(subvol);
    use_old_handles(hopen, hdir, view, false); // and without it

    if (requests) {
        FILE_BASIC_INFO readonly = { .FileAttributes = FILE_ATTRIBUTE_READONLY };

        SetFileInformationByHandle(hdir, FileBasicInfo, &readonly, sizeof(readonly)); // (only such a one can be sent)
        refused(send_by_handle(hdir, NULL, NULL), "sending a deleted subvolume", "before the commit");
        refused(send_by_handle(hkeep, hdir, NULL), "sending with a deleted parent", "before the commit");
        refused(send_by_handle(hkeep, NULL, hdir), "sending with a deleted clone source", "before the commit");
        received_by_handle(hdir); // (may work: the subvolume is still there)
        refused(snapshot_by_handle(hroot, hdir, L"copy"), "a snapshot of a deleted subvolume", "before the commit");
        refused(snapshot_by_handle(hdir, hkeep, L"copy"), "a snapshot into a deleted subvolume", "at the commit");
    }

    commit(letter);
    use_old_handles(hopen, hdir, view, true);

    if (requests) {
        refused(send_by_handle(hdir, NULL, NULL), "sending a deleted subvolume", "after the commit");
        refused(send_by_handle(hkeep, hdir, NULL), "sending with a deleted parent", "after the commit");
        refused(send_by_handle(hkeep, NULL, hdir), "sending with a deleted clone source", "after the commit");
        refused(received_by_handle(hdir), "marking a deleted subvolume as received", "after the commit");
        refused(snapshot_by_handle(hroot, hdir, L"copy"), "a snapshot of a deleted subvolume", "after the commit");
        refused(snapshot_by_handle(hdir, hkeep, L"copy"), "a snapshot into a deleted subvolume", "after the commit");
    }

    commit(letter);
    still_writable(letter);

    CloseHandle(hopen);
    UnmapViewOfFile(view);
    commit(letter);
    CloseHandle(hdir);
    commit(letter);
    still_writable(letter);

    if (requests) {
        if (!CreateDirectoryW(folder, NULL))
            die("making a folder");

        if (committed)
            commit(letter);

        h = open_path(folder, dir_access, OPEN_EXISTING);

        posix_delete(folder);
        refused(snapshot_by_handle(h, hkeep, L"copy"), "a snapshot into a deleted folder", "before the commit");
        commit(letter);
        refused(snapshot_by_handle(h, hkeep, L"copy"), "a snapshot into a deleted folder", "after the commit");
        CloseHandle(h);
    }

    CloseHandle(hkeep);
    CloseHandle(hroot);
    commit(letter);
    still_writable(letter);
}

static uint64_t free_space(const wchar_t* letter) {
    wchar_t root[8];
    ULARGE_INTEGER n;

    swprintf(root, 8, L"%lc:\\", letter[0]);

    if (!GetDiskFreeSpaceExW(root, NULL, NULL, &n))
        die("GetDiskFreeSpaceEx");

    return n.QuadPart;
}

static int cmd_delsubvol(const wchar_t* letter, int rounds) {
    uint64_t before = 0, after = 0;

    enable_manage_volume();

    for (int i = -4; i < rounds * 4; i++) { // the first four for what is allocated once
        if (!i)
            before = free_space(letter);

        delsubvol_round(letter, i & 1, i & 2, (unsigned)(i + 5) * 2);
    }

    // (a file that was mapped is let go of a little later)
    for (int i = 0; i < 90; i++) {
        commit(letter);

        after = free_space(letter);

        if (after + (4 << 20) >= before)
            break;

        Sleep(1000);
    }

    printf("DELSUBVOL rounds=%d free=%llu to %llu\n", rounds * 4, (unsigned long long)before, (unsigned long long)after);

    if (after + (4 << 20) < before) {
        printf("FAIL space was lost\n");

        return 1;
    }

    printf("DELSUBVOL_OK\n");

    return 0;
}

// ---- files made by FSCTL_BTRFS_MKNOD, and ACLs set as btrfs receive does it (test B26) ----

#define NODE_THREADS 6

static wchar_t node_dir[32];
static int node_count;
static volatile LONG* node_made;
static volatile LONG node_stop;

// all threads go through the same names, so most of the time several want the same one
static DWORD WINAPI node_thread(void* p) {
    bool by_request = (uintptr_t)p % 3 != 0;
    HANDLE dir = open_path(node_dir, FILE_ADD_FILE | FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    for (int i = 0; i < node_count; i++) {
        wchar_t name[16], path[48];

        swprintf(name, 16, L"node%d", i);

        if (by_request) {
            NTSTATUS status = make_node(dir, name, i % 10 ? L'f' : L'd', 0, 0);

            if (status >= 0)
                InterlockedIncrement(&node_made[i]);
            else if (status != STATUS_OBJECT_NAME_COLLISION) {
                fprintf(stderr, "FAIL making %ls beside others: %08lx\n", name, (unsigned long)status);
                exit(2);
            }
        } else {
            HANDLE h;

            swprintf(path, 48, L"%ls\\%ls", node_dir, name);

            h = CreateFileW(path, GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, CREATE_NEW, 0, NULL);

            if (h != INVALID_HANDLE_VALUE) {
                InterlockedIncrement(&node_made[i]);
                CloseHandle(h);
            } else if (GetLastError() != ERROR_FILE_EXISTS && GetLastError() != ERROR_ACCESS_DENIED) // (denied: a directory)
                die("creating a file beside the requests");
        }
    }

    CloseHandle(dir);

    return 0;
}

static DWORD WINAPI node_flusher(void* letter) {
    while (!node_stop)
        commit(letter);

    return 0;
}

// how much more nonpaged memory the driver has after files were made, and committed
static LONG kept_after(const wchar_t* letter, const wchar_t* prefix, bool by_request) {
    HANDLE dir = open_path(node_dir, FILE_ADD_FILE | SYNCHRONIZE, OPEN_EXISTING);
    LONG before, more = 0;

    commit(letter);

    before = nonpaged_pieces();

    for (int i = 0; i < node_count; i++) {
        wchar_t name[16], path[48];

        swprintf(name, 16, L"%ls%d", prefix, i);
        swprintf(path, 48, L"%ls\\%ls", node_dir, name);

        if (by_request)
            check(make_node(dir, name, L'f', 0, 0), "making a file");
        else
            CloseHandle(open_path(path, GENERIC_WRITE, CREATE_NEW));
    }

    for (int i = 0; i < 10; i++) { // until it has let go of them
        commit(letter);

        more = nonpaged_pieces() - before;

        if (more < node_count / 4)
            break;

        Sleep(1000);
    }

    CloseHandle(dir);

    return more;
}

static int cmd_mknods(const wchar_t* letter, int count) {
    HANDLE threads[NODE_THREADS], flusher, dir;
    int none = 0, twice = 0, seen = 0;
    WIN32_FIND_DATAW found;
    wchar_t path[48];
    LONG usual, requested;
    NTSTATUS status;
    HANDLE find;

    enable_manage_volume();

    node_count = count;
    node_made = calloc(count, sizeof(LONG));

    swprintf(node_dir, 32, L"%lc:\\mknods", letter[0]);

    if (!node_made || !CreateDirectoryW(node_dir, NULL))
        die("making the directory");

    flusher = CreateThread(NULL, 0, node_flusher, (void*)letter, 0, NULL);

    for (uintptr_t i = 0; i < NODE_THREADS; i++)
        threads[i] = CreateThread(NULL, 0, node_thread, (void*)i, 0, NULL);

    WaitForMultipleObjects(NODE_THREADS, threads, TRUE, INFINITE);

    node_stop = 1;

    WaitForSingleObject(flusher, INFINITE);

    for (int i = 0; i < count; i++) {
        none += !node_made[i];
        twice += node_made[i] > 1;
    }

    swprintf(path, 48, L"%ls\\node*", node_dir);

    find = FindFirstFileW(path, &found);

    if (find == INVALID_HANDLE_VALUE)
        die("listing the directory");

    do
        seen++;
    while (FindNextFileW(find, &found));

    FindClose(find);

    swprintf(path, 48, L"%lc:\\goes", letter[0]);

    if (!CreateDirectoryW(path, NULL))
        die("making the directory to delete");

    dir = open_path(path, FILE_ADD_FILE | SYNCHRONIZE, OPEN_EXISTING);

    posix_delete(path);

    status = make_node(dir, L"orphan", L'f', 0, 0);

    CloseHandle(dir);

    usual = kept_after(letter, L"usual", false);
    requested = kept_after(letter, L"asked", true);

    printf("MKNODS names=%d listed=%d nobody's=%d twice=%d deleted=%08lx kept=%ld of the usual, %ld of the requested\n",
           count, seen, none, twice, (unsigned long)status, usual, requested);

    if (none || twice || seen != count || status >= 0 || requested > usual + count / 4) {
        printf("FAIL files made by FSCTL_BTRFS_MKNOD\n");

        return 1;
    }

    printf("MKNODS_OK\n");

    return 0;
}

static int cmd_snapvolume(const wchar_t* letter) {
    wchar_t path[8];
    HANDLE dir, volume;
    NTSTATUS status;

    swprintf(path, 8, L"%lc:\\", letter[0]);

    dir = open_path(path, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    // (opened for its attributes only, the file system wouldn't be asked, and it wouldn't be its handle)
    volume = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (volume == INVALID_HANDLE_VALUE)
        die("opening the volume");

    status = snapshot_by_handle(dir, volume, L"ofvolume");

    printf("SNAPVOLUME status=%08lx\n", (unsigned long)status);

    if (status >= 0)
        return 1;

    printf("SNAPVOLUME_OK\n");

    return 0;
}

static int faults;

static void expect(bool right, const char* what, NTSTATUS status) {
    if (!right) {
        printf("FAIL %s: %08lx\n", what, (unsigned long)status);

        faults++;
    }
}

static NTSTATUS set_ea(HANDLE h, const char* name) {
    struct { ULONG next; UCHAR flags, name_len; USHORT value_len; char text[32]; } ea = { 0 };
    IO_STATUS_BLOCK iosb;

    ea.name_len = (UCHAR)strlen(name);
    ea.value_len = 5;

    strcpy(ea.text, name);
    memcpy(ea.text + ea.name_len + 1, "value", 5);

    return NtSetEaFile(h, &iosb, &ea, sizeof(ea));
}

static NTSTATUS rename_over(const wchar_t* path, const wchar_t* to, bool replace) {
    struct { FILE_RENAME_INFORMATION i; wchar_t more[64]; } r = { 0 };
    HANDLE h = CreateFileW(path, DELETE | SYNCHRONIZE, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING,
                           FILE_FLAG_BACKUP_SEMANTICS, NULL);

    IO_STATUS_BLOCK iosb;
    NTSTATUS status;

    if (h == INVALID_HANDLE_VALUE)
        return STATUS_ACCESS_DENIED;

    r.i.ReplaceIfExists = replace;
    r.i.FileNameLength = (ULONG)(wcslen(to) * sizeof(WCHAR));

    memcpy(r.i.FileName, to, r.i.FileNameLength);

    status = NtSetInformationFile(h, &iosb, &r, sizeof(r), (FILE_INFORMATION_CLASS)10); // FileRenameInformation

    CloseHandle(h);

    return status;
}

static NTSTATUS rename_by_handle(const wchar_t* path, const wchar_t* to) {
    return rename_over(path, to, false);
}

static void put_text(const wchar_t* path, const char* text) {
    HANDLE h = open_path(path, GENERIC_WRITE, OPEN_ALWAYS);
    DWORD n;

    if (!WriteFile(h, text, (DWORD)strlen(text), &n, NULL) || !SetEndOfFile(h))
        die("writing a small file");

    CloseHandle(h);
}

static bool text_is(const wchar_t* path, const char* text) {
    HANDLE h = open_path(path, GENERIC_READ, OPEN_EXISTING);
    char buf[64] = { 0 };
    DWORD n;
    bool same = ReadFile(h, buf, sizeof(buf) - 1, &n, NULL) && !strcmp(buf, text);

    CloseHandle(h);

    return same;
}

static void set_read_only(const wchar_t* path, bool on) {
    if (!SetFileAttributesW(path, FILE_ATTRIBUTE_DIRECTORY | (on ? FILE_ATTRIBUTE_READONLY : 0)))
        die("changing whether a subvolume is read-only");
}

static int cmd_oldhandles(const wchar_t* letter) {
    wchar_t outer[16], inner[24], file[32], other[32], root[8];
    btrfs_set_inode_info s = { 0 };
    btrfs_inode_info i;
    HANDLE h;
    NTSTATUS status;

    enable_manage_volume();
    swprintf(root, 8, L"%lc:\\", letter[0]);
    swprintf(outer, 16, L"%lsouter", root);
    swprintf(inner, 24, L"%ls\\inner", outer);
    make_subvol(root, L"outer");
    make_subvol(outer, L"inner");

    // a read-only subvolume: neither the attributes of its files nor the names in it change
    swprintf(file, 32, L"%ls\\file", outer);
    put_text(file, "in the outer one");

    h = open_path(file, FILE_WRITE_EA | FILE_READ_EA | SYNCHRONIZE, OPEN_EXISTING);
    status = set_ea(h, "BEFORE");

    expect(status >= 0, "attributes in a subvolume that can be written to", status);
    set_read_only(outer, true);

    status = set_ea(h, "AFTER");

    expect(status == STATUS_ACCESS_DENIED, "attributes set in a read-only subvolume", status);
    CloseHandle(h);

    status = rename_by_handle(inner, L"renamed");

    expect(status == STATUS_ACCESS_DENIED, "a subvolume in a read-only one renamed", status);

    h = CreateFileW(inner, DELETE, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING,
                    FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_DELETE_ON_CLOSE, NULL);

    expect(h == INVALID_HANDLE_VALUE, "a subvolume in a read-only one opened to be deleted", 0);

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    expect(!RemoveDirectoryW(inner), "a subvolume in a read-only one deleted", 0);

    if (GetFileAttributesW(inner) != INVALID_FILE_ATTRIBUTES) {
        swprintf(file, 32, L"%ls\\file", inner); // it isn't read-only itself
        put_text(file, "in the inner one");
        expect(text_is(file, "in the inner one"), "a file in the inner subvolume", 0);
        set_read_only(outer, false);

        status = rename_by_handle(inner, L"renamed");

        expect(status >= 0, "the subvolume renamed, now that it may be", status);
        swprintf(inner, 24, L"%ls\\renamed", outer);
        expect(DeleteFileW((swprintf(file, 32, L"%ls\\file", inner), file)) && RemoveDirectoryW(inner), "the subvolume deleted, now that it may be",
               (NTSTATUS)GetLastError());
    } else
        set_read_only(outer, false);

    // flags of an inode that nobody knows, or that need more than the flag (0x100000000: fs-verity)
    swprintf(file, 32, L"%lsflags", root);
    put_text(file, "flags");

    h = open_path(file, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);

    check(ctl(h, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &i, sizeof(i)), "FSCTL_BTRFS_GET_INODE_INFO");

    s.flags = i.flags | 0x100100000 | 0x80; // and BTRFS_INODE_NODUMP, which is known
    s.flags_changed = TRUE;

    check(ctl(h, FSCTL_BTRFS_SET_INODE_INFO, &s, sizeof(s), NULL, 0), "FSCTL_BTRFS_SET_INODE_INFO");
    check(ctl(h, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &i, sizeof(i)), "FSCTL_BTRFS_GET_INODE_INFO");
    expect(!(i.flags & 0x100100000) && i.flags & 0x80, "the inode's flags", (NTSTATUS)(i.flags >> 8));
    CloseHandle(h);

    // the data of a file with two names, one of them open
    swprintf(file, 32, L"%lsname1", root);
    swprintf(other, 32, L"%lsname2", root);
    put_text(file, "data");

    if (!CreateHardLinkW(other, file, NULL))
        die("making a second name");

    h = open_path(other, GENERIC_READ, OPEN_EXISTING);
    status = rename_by_handle(file, L":stream:$DATA");

    if (status >= 0)
        expect(text_is(file, "") && text_is(other, ""), "a file whose data became a stream, by both names", status);
    else
        expect(text_is(file, "data") && text_is(other, "data"), "a file whose data didn't become a stream, by both names", status);

    CloseHandle(h);
    put_text(other, "new data");
    expect(text_is(file, "new data"), "what was written through one name, read through the other", 0);

    printf("OLDHANDLES faults=%d, data to a stream: %08lx\n", faults, (unsigned long)status);

    if (faults)
        return 1;

    printf("OLDHANDLES_OK\n");

    return 0;
}

static NTSTATUS set_xattr(HANDLE h, const char* name, const void* value, USHORT len) {
    const USHORT n = (USHORT)strlen(name);
    btrfs_set_xattr* x = calloc(1, sizeof(*x) + n + len);
    NTSTATUS status;

    x->namelen = n;
    x->valuelen = len;

    memcpy(x->data, name, n);

    if (len)
        memcpy(x->data + n, value, len);

    status = ctl(h, FSCTL_BTRFS_SET_XATTR, x, (ULONG)(offsetof(btrfs_set_xattr, data) + n + len), NULL, 0);

    free(x);

    return status;
}

static NTSTATUS set_acl_xattr(HANDLE h, const void* sd, USHORT len) {
    return set_xattr(h, "security.NTACL", sd, len);
}

// Whether what path belongs to has the xattr, with that value.
static bool has_xattr(const wchar_t* path, const char* name, const char* value) {
    static char buf[1 << 16];
    btrfs_set_xattr* x = (btrfs_set_xattr*)buf;
    HANDLE h = open_path(path, GENERIC_READ, OPEN_EXISTING);

    memset(buf, 0, sizeof(buf));
    check(ctl(h, FSCTL_BTRFS_GET_XATTRS, NULL, 0, buf, sizeof(buf)), "FSCTL_BTRFS_GET_XATTRS");
    CloseHandle(h);

    for (; x->valuelen; x = (btrfs_set_xattr*)&x->data[x->namelen + x->valuelen]) {
        if (x->namelen == strlen(name) && !memcmp(x->data, name, x->namelen))
            return x->valuelen == strlen(value) && !memcmp(x->data + x->namelen, value, x->valuelen);
    }

    return false;
}

// A stream that becomes the file's data, and data that become a stream. What else the file has stays: its name, its other
// streams, its attributes. The second half is for after the volume has been mounted again.
static int cmd_streams(const wchar_t* letter, bool again) {
    wchar_t to_data[24], to_stream[24], gone[24], name[40];
    NTSTATUS status;
    HANDLE h;

    swprintf(to_data, 24, L"%lc:\\to_data", letter[0]);
    swprintf(to_stream, 24, L"%lc:\\to_stream", letter[0]);
    swprintf(gone, 24, L"%lc:\\gone", letter[0]);

    if (!again) {
        put_text(to_data, "");
        put_text((swprintf(name, 40, L"%ls:first", to_data), name), "of the first stream");
        put_text((swprintf(name, 40, L"%ls:second", to_data), name), "of the second stream");
        SetFileAttributesW(to_data, FILE_ATTRIBUTE_HIDDEN | FILE_ATTRIBUTE_ARCHIVE);

        h = CreateFileW((swprintf(name, 40, L"%ls:second", to_data), name), GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, OPEN_EXISTING, 0, NULL);
        status = set_xattr(h, "trusted.through a stream", "value", 5);

        expect(status >= 0, "an xattr set through a stream's handle", status);
        CloseHandle(h);
        put_text(to_stream, "of the file");
        put_text((swprintf(name, 40, L"%ls:second", to_stream), name), "of another stream");
        put_text(gone, "of a file to be deleted");
        commit(letter);

        status = rename_over((swprintf(name, 40, L"%ls:first", to_data), name), L"::$DATA", true);

        expect(status >= 0, "a stream made the file's data", status);

        status = rename_by_handle(to_stream, L":first:$DATA");

        expect(status >= 0, "the file's data made a stream", status);

        status = rename_by_handle(gone, L":first:$DATA");

        expect(status >= 0, "the data of a file to be deleted made a stream", status);
        put_text((swprintf(name, 40, L"%ls:first", gone), name), "written by its new name");
        expect(DeleteFileW(gone), "a file deleted whose data had become a stream", (NTSTATUS)GetLastError());
        commit(letter);
    }

    expect(text_is(to_data, "of the first stream"), "the data that were a stream", 0);
    expect(GetFileAttributesW((swprintf(name, 40, L"%ls:first", to_data), name)) == INVALID_FILE_ATTRIBUTES, "the stream that is the data now", 0);
    expect(text_is((swprintf(name, 40, L"%ls:second", to_data), name), "of the second stream"), "the other stream of the same file", 0);
    expect(has_xattr(to_data, "trusted.through a stream", "value"), "the xattr that was set through a stream's handle", 0);
    expect(has_xattr((swprintf(name, 40, L"%ls:second", to_data), name), "trusted.through a stream", "value"), "the xattr, asked for through a stream", 0);
    expect(GetFileAttributesW(to_data) == (FILE_ATTRIBUTE_HIDDEN | FILE_ATTRIBUTE_ARCHIVE), "the file's attributes",
           (NTSTATUS)GetFileAttributesW(to_data));

    expect(text_is(to_stream, ""), "the file whose data became a stream", 0);
    expect(text_is((swprintf(name, 40, L"%ls:first", to_stream), name), "of the file"), "the stream that was the data", 0);
    expect(text_is((swprintf(name, 40, L"%ls:second", to_stream), name), "of another stream"), "the other stream of that file", 0);
    expect(GetFileAttributesW(gone) == INVALID_FILE_ATTRIBUTES, "the deleted file", 0);

    if (faults)
        return 1;

    printf(again ? "STREAMSAGAIN_OK\n" : "STREAMS_OK\n");

    return 0;
}

// Files of each kind, opened by ID before anyone has opened them by name: the driver has to find out what they are. It
// goes by that later on too, when they are opened by name or renamed.
static int cmd_byid(const wchar_t* path) {
    static const struct { const wchar_t* name; int type; } kinds[] = {
        { L"file", 1 }, { L"dir", 2 }, { L"chr", 3 }, { L"blk", 4 }, { L"fifo", 5 }, { L"sock", 6 }, { L"sym", 7 }
    };

    static uint64_t buf[1 << 13];
    HANDLE dir = open_path(path, GENERIC_READ, OPEN_EXISTING);
    int seen = 0;

    if (!GetFileInformationByHandleEx(dir, FileIdBothDirectoryInfo, buf, sizeof(buf)))
        die("listing");

    for (FILE_ID_BOTH_DIR_INFO* e = (FILE_ID_BOTH_DIR_INFO*)buf;; e = (FILE_ID_BOTH_DIR_INFO*)((uint8_t*)e + e->NextEntryOffset)) {
        for (size_t i = 0; i < sizeof(kinds) / sizeof(kinds[0]); i++) {
            FILE_ID_DESCRIPTOR id = { .dwSize = sizeof(id), .Type = FileIdType, .FileId = e->FileId };
            wchar_t from[MAX_PATH], to[MAX_PATH], inside[MAX_PATH];
            btrfs_inode_info ii[2] = { 0 };
            HANDLE h[2];

            if (e->FileNameLength != wcslen(kinds[i].name) * sizeof(WCHAR) || memcmp(e->FileName, kinds[i].name, e->FileNameLength))
                continue;

            seen++;

            swprintf(from, MAX_PATH, L"%ls\\%ls", path, kinds[i].name);
            swprintf(to, MAX_PATH, L"%ls\\%ls.renamed", path, kinds[i].name);

            h[0] = OpenFileById(dir, &id, FILE_READ_ATTRIBUTES, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL,
                                FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT);

            if (h[0] == INVALID_HANDLE_VALUE) {
                printf("%ls by ID: error %lu\n", kinds[i].name, GetLastError());

                faults++;

                continue;
            }

            h[1] = open_path(from, FILE_READ_ATTRIBUTES, OPEN_EXISTING);

            for (int j = 0; j < 2; j++) {
                check(ctl(h[j], FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, &ii[j], sizeof(ii[j])), "FSCTL_BTRFS_GET_INODE_INFO");

                if (ii[j].type != kinds[i].type) {
                    printf("%ls by %s is of type %d\n", kinds[i].name, j ? "name" : "ID", ii[j].type);

                    faults++;
                }
            }

            swprintf(inside, MAX_PATH, L"%ls\\inside", from);
            expect(GetFileAttributesW(inside) == INVALID_FILE_ATTRIBUTES, "nothing is in it", 0);
            expect(MoveFileW(from, to), "renaming it", (NTSTATUS)GetLastError());
            CloseHandle(h[0]);
            CloseHandle(h[1]);
        }

        if (!e->NextEntryOffset)
            break;
    }

    expect(seen == 7, "all kinds of files are there", seen);

    if (faults)
        return 1;

    printf("BYID_OK\n");

    return 0;
}

static int cmd_usage(const wchar_t* letter) {
    uint8_t* buf = calloc(1, 1 << 16);
    btrfs_usage* u = (btrfs_usage*)buf;

    check(ctl(open_root(letter), FSCTL_BTRFS_GET_USAGE, NULL, 0, buf, 1 << 16), "FSCTL_BTRFS_GET_USAGE");
    printf("USAGE");

    for (;; u = (btrfs_usage*)((uint8_t*)u + u->next_entry)) {
        uint64_t sum = 0, copies = u->type & 0x70 ? 2 : 1; // BLOCK_FLAG_RAID1, _DUPLICATE and _RAID10

        for (uint64_t d = 0; d < u->num_devices; d++)
            sum += u->devices[d].alloc;

        printf(" type=%llx size=%llu disks=%llu sum=%llu;", (unsigned long long)u->type, (unsigned long long)u->size,
               (unsigned long long)u->num_devices, (unsigned long long)sum);

        // (a chunk over three disks may not divide evenly)
        if (sum > u->size * copies || sum + 65536 * 64 < u->size * copies)
            faults++;

        if (!u->next_entry)
            break;
    }

    printf("\n");

    if (faults)
        return 1;

    printf("USAGE_OK\n");

    return 0;
}

static int cmd_aclagain(const wchar_t* path, const wchar_t* sddl) {
    PSECURITY_DESCRIPTOR sd;
    ULONG len;
    HANDLE h;

    enable_manage_volume();

    if (!ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl, SDDL_REVISION_1, &sd, &len))
        die("reading the SDDL");

    h = open_path(path, FILE_WRITE_ATTRIBUTES | WRITE_DAC | WRITE_OWNER | SYNCHRONIZE, OPEN_EXISTING);

    check(set_acl_xattr(h, sd, (USHORT)len), "setting the ACL");
    commit(path);
    check(set_acl_xattr(h, NULL, 0), "removing the ACL");
    check(set_acl_xattr(h, sd, (USHORT)len), "setting the ACL again");
    CloseHandle(h);
    commit(path);
    printf("ACLAGAIN_OK\n");

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    const wchar_t* c = argc > 2 ? argv[1] : L"";

    if (argc >= 4 && !wcscmp(c, L"subvol"))
        return cmd_subvol(argv[2], argv[3]);

    if (argc >= 5 && !wcscmp(c, L"snapshot"))
        return cmd_snapshot(argv[2], argv[3], argv[4], argc >= 6);

    if (!wcscmp(c, L"compress"))
        return cmd_compress(argv[2]);

    if (!wcscmp(c, L"streams") || !wcscmp(c, L"streamsagain"))
        return cmd_streams(argv[2], !wcscmp(c, L"streamsagain"));

    if (!wcscmp(c, L"nocow"))
        return cmd_nocow(argv[2]);

    if (!wcscmp(c, L"info"))
        return cmd_info(argv[2]);

    if (argc >= 4 && !wcscmp(c, L"reflink"))
        return cmd_reflink(argv[2], argv[3]);

    if (!wcscmp(c, L"scrub"))
        return cmd_scrub(argv[2]);

    if (!wcscmp(c, L"balance"))
        return cmd_balance(argv[2], argc >= 4 ? argv[3] : NULL);

    if (argc >= 5 && !wcscmp(c, L"balusage"))
        return cmd_balusage(argv[2], _wtoi(argv[3]), _wtoi(argv[4]));

    if (!wcscmp(c, L"devices"))
        return cmd_devices(argv[2]);

    if (argc >= 4 && !wcscmp(c, L"adddev"))
        return cmd_adddev(argv[2], argv[3]);

    if (argc >= 4 && !wcscmp(c, L"rmdev"))
        return cmd_rmdev(argv[2], _wcstoui64(argv[3], NULL, 10), argc >= 5 && !wcscmp(argv[4], L"stop"));

    if (argc >= 4 && !wcscmp(c, L"busy"))
        return cmd_busy(argv[2], _wcstoui64(argv[3], NULL, 10));

    if (argc >= 5 && !wcscmp(c, L"resize"))
        return cmd_resize(argv[2], _wcstoui64(argv[3], NULL, 10), _wcstoui64(argv[4], NULL, 10));

    if (!wcscmp(c, L"flush"))
        return cmd_flush(argv[2]);

    if (!wcscmp(c, L"fill"))
        return cmd_fill(argv[2]);

    if (argc >= 6 && !wcscmp(c, L"stress"))
        return cmd_stress(argv[2], argv[3], _wcstoui64(argv[4], NULL, 10), argv[5], argc >= 7 ? argv[6] : NULL);

    if (argc >= 4 && !wcscmp(c, L"fragcomp"))
        return cmd_fragcomp(argv[2], !wcscmp(argv[3], L"prop"));

    if (!wcscmp(c, L"symwrite"))
        return cmd_symwrite(argv[2]);

    if (argc >= 4 && !wcscmp(c, L"reread"))
        return cmd_reread(argv[2], _wtoi(argv[3]));

    if (!wcscmp(c, L"rpointers"))
        return cmd_rpointers(argv[2]);

    if (!wcscmp(c, L"fullstress"))
        return cmd_fullstress(argv[2], argc >= 4 && !wcscmp(argv[3], L"half"));

    if (argc >= 6 && !wcscmp(c, L"inode"))
        return cmd_inode(argv[2], argv[3], argv[4], argv[5]);

    if (argc >= 4 && !wcscmp(c, L"stream"))
        return cmd_stream(argv[2], argv[3], argc >= 5 ? argv[4] : NULL);

    if (argc >= 5 && !wcscmp(c, L"mknod"))
        return cmd_mknod(argv[2], argv[3], argv[4][0], argc >= 7 ? _wtoi(argv[5]) : 0, argc >= 7 ? _wtoi(argv[6]) : 0);

    if (!wcscmp(c, L"byid"))
        return cmd_byid(argv[2]);

    if (argc >= 4 && !wcscmp(c, L"mknods"))
        return cmd_mknods(argv[2], _wtoi(argv[3]));

    if (!wcscmp(c, L"oldhandles"))
        return cmd_oldhandles(argv[2]);

    if (!wcscmp(c, L"usage"))
        return cmd_usage(argv[2]);

    if (!wcscmp(c, L"snapvolume"))
        return cmd_snapvolume(argv[2]);

    if (argc >= 4 && !wcscmp(c, L"aclagain"))
        return cmd_aclagain(argv[2], argv[3]);

    if (argc >= 5 && !wcscmp(c, L"send"))
        return cmd_send(argv[2], argv[3], argv[4], argc - 5, argv + 5);

    if (argc >= 4 && !wcscmp(c, L"sendcancel"))
        return cmd_sendcancel(argv[2], _wtoi(argv[3]));

    if (argc >= 4 && !wcscmp(c, L"senddismount"))
        return cmd_senddismount(argv[2], argv[3]);

    if (argc >= 4 && !wcscmp(c, L"delsubvol"))
        return cmd_delsubvol(argv[2], _wtoi(argv[3]));

    fprintf(stderr, "usage: see btrtest.c\n");

    return 1;
}
