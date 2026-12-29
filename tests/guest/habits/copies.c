// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for copying and cloning files.

#include "habits.h"

// A copy has the same contents as the file, including what's only in the cache. Windows clones
// blocks if it can.
void check_copy_of_a_file_being_written(void) {
    DWORD flags = 0;
    wchar_t root[MAX_PATH];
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

    GetVolumePathNameW(dir, root, MAX_PATH);
    GetVolumeInformationW(root, NULL, 0, NULL, NULL, &flags, NULL, 0);

    if (flags & FILE_SUPPORTS_BLOCK_REFCOUNTING) {
        DUPLICATE_EXTENTS_DATA d = { .FileHandle = src, .SourceFileOffset.QuadPart = 0,
                                     .TargetFileOffset.QuadPart = 8 * 4096,
                                     .ByteCount.QuadPart = 32 * 4096 };

        DWORD n;

        dst = open_file(L"clone", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        fill_pages(dst, 64, 'x');
        FlushFileBuffers(dst);
        fill_pages(dst, 64, 'y');
        fill_pages(src, 64, 'c');

        if (!DeviceIoControl(dst, FSCTL_DUPLICATE_EXTENTS_TO_FILE, &d, sizeof(d), NULL, 0, &n, NULL))
            report("FSCTL_DUPLICATE_EXTENTS_TO_FILE: error %lu", GetLastError());

        check_pages(dst, 0, 8, 'y', "the target before the clone");
        check_pages(dst, 8, 40, 'c', "the clone");
        check_pages(dst, 40, 64, 'y', "the target after the clone");
        CloseHandle(dst);
    }

    CloseHandle(src);
}
