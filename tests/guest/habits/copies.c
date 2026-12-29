// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for copying and cloning files.

#include "habits.h"

static bool has_block_cloning(void) {
    wchar_t root[MAX_PATH];
    DWORD flags = 0;

    GetVolumePathNameW(dir, root, MAX_PATH);
    GetVolumeInformationW(root, NULL, 0, NULL, NULL, &flags, NULL, 0);

    return flags & FILE_SUPPORTS_BLOCK_REFCOUNTING;
}

static bool clone_pages(HANDLE src, unsigned from, HANDLE dst, unsigned to, unsigned pages) {
    DUPLICATE_EXTENTS_DATA d = { .FileHandle = src, .SourceFileOffset.QuadPart = from * 4096ll,
                                 .TargetFileOffset.QuadPart = to * 4096ll,
                                 .ByteCount.QuadPart = pages * 4096ll };
    DWORD n;

    return DeviceIoControl(dst, FSCTL_DUPLICATE_EXTENTS_TO_FILE, &d, sizeof(d), NULL, 0, &n, NULL);
}

// A copy has the same contents as the file, including what's only in the cache. Windows clones
// blocks if it can.
void check_copy_of_a_file_being_written(void) {
    HANDLE src, dst;

    src = open_file(L"src", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    fill_pages(src, 64, 'a');
    FlushFileBuffers(src);
    fill_pages(src, 64, 'b');

    if (!CopyFileW(get_path(L"src"), get_path(L"copy"), FALSE))
        report("CopyFile: error %lu", GetLastError());

    dst = open_file(L"copy", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    check_pages(dst, 0, 64, 'b', "the copy");
    CloseHandle(dst);

    if (has_block_cloning()) {
        dst = open_file(L"clone", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        fill_pages(dst, 64, 'x');
        FlushFileBuffers(dst);
        fill_pages(dst, 64, 'y');
        fill_pages(src, 64, 'c');

        if (!clone_pages(src, 0, dst, 8, 32))
            report("FSCTL_DUPLICATE_EXTENTS_TO_FILE: error %lu", GetLastError());

        check_pages(dst, 0, 8, 'y', "the target before the clone");
        check_pages(dst, 8, 40, 'c', "the clone");
        check_pages(dst, 40, 64, 'y', "the target after the clone");
        CloseHandle(dst);
    }

    CloseHandle(src);
}

// Whoever has locked a range of a file can clone it, using the handle with the lock. Others can't.
void check_clone_of_a_locked_range(void) {
    HANDLE src, dst, other;

    if (!has_block_cloning())
        return;

    src = open_file(L"locked_src", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    other = open_file(L"locked_src", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    dst = open_file(L"locked_dst", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    fill_pages(src, 32, 's');
    fill_pages(dst, 32, 'd');

    if (!LockFileEx(src, LOCKFILE_EXCLUSIVE_LOCK | LOCKFILE_FAIL_IMMEDIATELY, 0, 32 * 4096, 0, &(OVERLAPPED){ 0 }))
        report("LockFileEx: error %lu", GetLastError());

    if (clone_pages(other, 0, dst, 0, 32))
        report("a range that another handle has locked was cloned");
    else if (GetLastError() != ERROR_LOCK_VIOLATION)
        report("locked by another handle: error %lu", GetLastError());

    if (!clone_pages(src, 0, dst, 0, 32))
        report("locked by the same handle: error %lu", GetLastError());

    check_pages(dst, 0, 32, 's', "the clone");
    CloseHandle(dst);
    CloseHandle(other);
    CloseHandle(src);
}
