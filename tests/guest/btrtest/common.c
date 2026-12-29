// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "btrtest.h"

int faults;

void die(const char* what) {
    fprintf(stderr, "FAIL %s: error %lu\n", what, GetLastError());
    exit(2);
}

void check(NTSTATUS status, const char* what) {
    if (status < 0) {
        fprintf(stderr, "FAIL %s: %08lx\n", what, (unsigned long)status);
        exit(2);
    }
}

void expect(bool right, const char* what, NTSTATUS status) {
    if (!right) {
        printf("FAIL %s: %08lx\n", what, (unsigned long)status);

        faults++;
    }
}

// This returns the NTSTATUS of WinBtrfs' control codes, as not all of them have an equivalent Win32
// error.
NTSTATUS ctl(HANDLE h, ULONG code, void* in, ULONG inlen, void* out, ULONG outlen) {
    IO_STATUS_BLOCK iosb;

    return NtFsControlFile(h, NULL, NULL, NULL, &iosb, code, in, inlen, out, outlen);
}

// needed for scrub, balance and send
void enable_manage_volume(void) {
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

HANDLE open_path(const wchar_t* path, DWORD access, DWORD disposition) {
    HANDLE h = CreateFileW(path, access, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL, disposition,
                           FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("open");

    return h;
}

HANDLE open_root(const wchar_t* letter) {
    wchar_t path[8];

    enable_manage_volume();
    swprintf(path, 8, L"%lc:\\", letter[0]);

    return open_path(path, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
}

HANDLE open_volume(const wchar_t* letter) {
    wchar_t path[8];
    HANDLE volume;

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    volume = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING,
                         0, NULL);

    if (volume == INVALID_HANDLE_VALUE)
        die("opening the volume");

    return volume;
}

// Flushes the whole volume, which also does a commit.
void commit(const wchar_t* letter) {
    HANDLE volume = open_volume(letter);

    if (!FlushFileBuffers(volume))
        die("flushing the volume");

    CloseHandle(volume);
}

void dismount(const wchar_t* letter) {
    HANDLE volume = open_volume(letter);
    DWORD ret;

    if (!DeviceIoControl(volume, FSCTL_DISMOUNT_VOLUME, NULL, 0, NULL, 0, &ret, NULL))
        die("dismounting");

    CloseHandle(volume);
}

typedef struct {
    ULONG Tag, PagedAllocs, PagedFrees;
    SIZE_T PagedUsed;
    ULONG NonPagedAllocs, NonPagedFrees;
    SIZE_T NonPagedUsed;
} pool_tag;

// Returns the kernel's statistics for WinBtrfs' memory.
static pool_tag driver_memory(void) {
    ULONG size = 1 << 20;
    ULONG* buf = malloc(size);
    pool_tag found = { 0 };

    while (buf &&
           NtQuerySystemInformation((SYSTEM_INFORMATION_CLASS)22, buf, size, NULL) == STATUS_INFO_LENGTH_MISMATCH)
        buf = realloc(buf, size *= 2);

    if (!buf)
        die("asking for the pool's tags");

    for (ULONG i = 0; i < buf[0]; i++) {
        const pool_tag* t = (const pool_tag*)(buf + 2) + i;

        if (t->Tag == 0x7442484D)      // ALLOC_TAG in btrfs_drv.h
            found = *t;
    }

    free(buf);

    if (!found.Tag)
        die("finding WinBtrfs' tag");

    return found;
}

// Returns the number of nonpaged allocations of WinBtrfs.
LONG nonpaged_pieces(void) {
    pool_tag memory = driver_memory();

    return (LONG)(memory.NonPagedAllocs - memory.NonPagedFrees);
}

LONG paged_pieces(void) {
    pool_tag memory = driver_memory();

    return (LONG)(memory.PagedAllocs - memory.PagedFrees);
}
