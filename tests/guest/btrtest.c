// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi
//
// btrtest.exe: what WinBtrfs offers beyond files (its control codes; tests B4 to B6)
//   subvol <dir> <name>                  makes a subvolume
//   snapshot <subvolume> <dir> <name> [ro]  makes a snapshot of it
//   compress <file or dir>               turns compression on
//   info <file>                          "INFO subvol=N inode=N size=uncompressed/zlib/lzo/zstd"
//   reflink <from> <to>                  clones a file (its extents are shared)
//   scrub <letter>                       scrubs; "SCRUB errors=N recovered=N"
//   balance <letter> [convert to this metadata/data profile: single|dup]
//   fill <file>                          writes until the volume is full; "FILL bytes=N error=N"
// Each ends with "<COMMAND>_OK" if it worked.

#define WIN32_NO_STATUS
#include <windows.h>
#undef WIN32_NO_STATUS
#include <winioctl.h>
#include <winternl.h>
#include <ntstatus.h>
#include <stdint.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <wchar.h>
#include "../../btrfs/src/btrfsioctl.h"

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

static HANDLE open_root(const wchar_t* letter) {
    wchar_t path[8];
    TOKEN_PRIVILEGES tp = { .PrivilegeCount = 1 };
    HANDLE token;

    // scrub and balance ask for it
    if (!OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES, &token) ||
        !LookupPrivilegeValueW(NULL, L"SeManageVolumePrivilege", &tp.Privileges[0].Luid))
        die("token");
    tp.Privileges[0].Attributes = SE_PRIVILEGE_ENABLED;
    if (!AdjustTokenPrivileges(token, FALSE, &tp, 0, NULL, NULL) || GetLastError() != ERROR_SUCCESS)
        die("AdjustTokenPrivileges");
    CloseHandle(token);
    swprintf(path, 8, L"%lc:\\", letter[0]);
    return open_path(path, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
}

static int cmd_subvol(const wchar_t* dir, const wchar_t* name) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_create_subvol, name) + n;
    btrfs_create_subvol* b = calloc(1, len + sizeof(WCHAR));
    HANDLE h = open_path(dir, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    b->namelen = (USHORT)n;
    memcpy(b->name, name, n);
    check(ctl(h, FSCTL_BTRFS_CREATE_SUBVOL, b, (ULONG)len, NULL, 0), "FSCTL_BTRFS_CREATE_SUBVOL");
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
    if (!DeviceIoControl(t, CTL_CODE(FILE_DEVICE_FILE_SYSTEM, 209, METHOD_BUFFERED, FILE_WRITE_DATA), &d, sizeof(d), NULL, 0, &ret, NULL))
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

static int cmd_balance(const wchar_t* letter, const wchar_t* profile) {
    HANDLE h = open_root(letter);
    btrfs_start_balance b = { 0 };
    btrfs_query_balance q;

    for (int i = 0; i < 3; i++) {
        b.opts[i].flags = BTRFS_BALANCE_OPTS_ENABLED;
        if (profile) {
            b.opts[i].flags |= BTRFS_BALANCE_OPTS_CONVERT;
            b.opts[i].convert = wcscmp(profile, L"dup") ? BTRFS_AVAIL_ALLOC_BIT_SINGLE : 0x20; // BLOCK_FLAG_DUPLICATE
        }
    }
    check(ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0), "FSCTL_BTRFS_START_BALANCE");
    do {
        Sleep(500);
        check(ctl(h, FSCTL_BTRFS_QUERY_BALANCE, NULL, 0, &q, sizeof(q)), "FSCTL_BTRFS_QUERY_BALANCE");
    } while (q.status & (BTRFS_BALANCE_RUNNING | BTRFS_BALANCE_PAUSED));
    if (q.status & BTRFS_BALANCE_ERROR)
        check(q.error, "balance");
    printf("BALANCE_OK\n");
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

int wmain(int argc, wchar_t** argv) {
    const wchar_t* c = argc > 2 ? argv[1] : L"";

    if (argc >= 4 && !wcscmp(c, L"subvol"))
        return cmd_subvol(argv[2], argv[3]);
    if (argc >= 5 && !wcscmp(c, L"snapshot"))
        return cmd_snapshot(argv[2], argv[3], argv[4], argc >= 6);
    if (!wcscmp(c, L"compress"))
        return cmd_compress(argv[2]);
    if (!wcscmp(c, L"info"))
        return cmd_info(argv[2]);
    if (argc >= 4 && !wcscmp(c, L"reflink"))
        return cmd_reflink(argv[2], argv[3]);
    if (!wcscmp(c, L"scrub"))
        return cmd_scrub(argv[2]);
    if (!wcscmp(c, L"balance"))
        return cmd_balance(argv[2], argc >= 4 ? argv[3] : NULL);
    if (!wcscmp(c, L"fill"))
        return cmd_fill(argv[2]);
    fprintf(stderr, "usage: see btrtest.c\n");
    return 1;
}
