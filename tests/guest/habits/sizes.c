// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for the sizes of files and their allocation.

#include "habits.h"

static void check_with_space(LONGLONG space) {
    static const char zeros[4096];
    HANDLE h = create_allocated(L"allocated", space, FILE_CREATE);
    LARGE_INTEGER size = { 0 };

    if (h == INVALID_HANDLE_VALUE)
        return;

    if (GetFileSizeEx(h, &size) && size.QuadPart != 0)
        report("with %lld bytes allocated its size is %lld", space, size.QuadPart);

    write_at(h, 0, "beginning", 9);
    FlushFileBuffers(h);
    write_at(h, 900000, "end", 3);
    FlushFileBuffers(h);
    write_at(h, 3, "INN", 3);
    FlushFileBuffers(h);
    CloseHandle(h);

    h = open_file(L"allocated", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!has_at(h, 0, "begINNing", 9) || !has_at(h, 9, zeros, sizeof(zeros)) ||
        !has_at(h, 900000 - 4096, zeros, sizeof(zeros)) || !has_at(h, 900000, "end", 3))
        report("with %lld bytes allocated it has other contents", space);

    set_size(h, 5);
    CloseHandle(h);

    if (!has_content(L"allocated", "begIN"))
        report("with %lld bytes allocated and cut short it has other contents", space);

    DeleteFileW(get_path(L"allocated"));
}

// Allocating space for a file doesn't change its size. Beyond its small beginning the file has to
// be zeroes.
void check_space_allocated(void) {
    check_with_space(100);
    check_with_space(1 << 20);
}

// Returns the allocation size of a file according to the directory listing, or -1 if it isn't
// listed.
static LONGLONG get_listed_space(const wchar_t* name) {
    static __attribute__((aligned(8))) BYTE list[65536];
    HANDLE h = open_file(L"", FILE_LIST_DIRECTORY, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    LONGLONG space = -1;

    while (space < 0 && GetFileInformationByHandleEx(h, FileFullDirectoryInfo, list, sizeof(list))) {
        const FILE_FULL_DIR_INFO* entry = (const FILE_FULL_DIR_INFO*)list;

        while (true) {
            if (entry->FileNameLength == wcslen(name) * sizeof(WCHAR) &&
                !memcmp(entry->FileName, name, entry->FileNameLength))
                space = entry->AllocationSize.QuadPart;

            if (!entry->NextEntryOffset)
                break;

            entry = (const FILE_FULL_DIR_INFO*)((const BYTE*)entry + entry->NextEntryOffset);
        }
    }

    CloseHandle(h);

    return space;
}

// Checks the allocation size returned for a handle after everything that changes it.
void check_space_told(void) {
    enum { ALLOCATE, CUT, WRITE, FLUSH, REOPEN, OTHER };
    static const struct {
        const char* what;
        int does;
        LONGLONG size;
        LONGLONG want;
    } steps[] = {
        { "64 KiB allocated for a new file", ALLOCATE, 65536, 65536 },
        { "its size set to 1", CUT, 1, 4096 },
        { "a byte written", WRITE, 1, 4096 },
        { "flushed", FLUSH, 0, 4096 },
        { "asked by another handle", OTHER, 0, 4096 },
        { "its size set to 5000", CUT, 5000, 8192 },
        { "its size set to 100000", CUT, 100000, 102400 },
        { "its size set to 5000 again", CUT, 5000, 8192 },
        { "128 KiB allocated", ALLOCATE, 131072, 131072 },
        { "20000 bytes written", WRITE, 20000, 131072 },
        { "cut to what it has", CUT, 20000, 20480 },
        { "32 KiB allocated", ALLOCATE, 32768, 32768 },
        { "closed and opened", REOPEN, 0, 20480 },
        { "64 KiB allocated for an old file", ALLOCATE, 65536, 65536 },
        { "its size set to 60000", CUT, 60000, 61440 },
        { "closed and opened again", REOPEN, 0, 61440 },
    };
    static char data[20000];
    HANDLE h = open_file(L"told", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    for (size_t i = 0; i < ARRAYSIZE(steps); i++) {
        FILE_ALLOCATION_INFO space = { .AllocationSize.QuadPart = steps[i].size };
        FILE_STANDARD_INFO info = { 0 };
        HANDLE asked = h;

        switch (steps[i].does) {
        case ALLOCATE:
            if (!SetFileInformationByHandle(h, FileAllocationInfo, &space, sizeof(space)))
                report("%s: error %lu", steps[i].what, GetLastError());

            break;
        case CUT:
            set_size(h, steps[i].size);

            break;
        case WRITE:
            write_at(h, 0, data, (DWORD)steps[i].size);

            break;
        case FLUSH:
            FlushFileBuffers(h);

            break;
        case REOPEN:
            CloseHandle(h);
            asked = h = open_file(L"told", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

            break;
        case OTHER:
            asked = open_file(L"told", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

            break;
        }

        GetFileInformationByHandleEx(asked, FileStandardInfo, &info, sizeof(info));

        if (info.AllocationSize.QuadPart != steps[i].want)
            report("%s: it takes %lld bytes instead of %lld", steps[i].what, info.AllocationSize.QuadPart, steps[i].want);

        if (get_listed_space(L"told") != steps[i].want)
            report("%s: listed with %lld bytes instead of %lld", steps[i].what, get_listed_space(L"told"), steps[i].want);

        if (asked != h)
            CloseHandle(asked);
    }

    CloseHandle(h);
    DeleteFileW(get_path(L"told"));
}

// Extends a small file that's already on disk, and truncates it to a size in between before this
// gets written.
void check_cut_after_growing(void) {
    static const struct { DWORD small, longer, cut; } sizes[] = {
        { 1000, 3858, 2452 }, { 2000, 4096, 2049 }, { 100, 1500, 700 }, { 1500, 9000, 3000 }, { 3000, 6000, 5000 }
    };

    for (int i = 0; i < 5; i++) {
        LARGE_INTEGER size = { 0 };
        char data[9000];
        HANDLE h = open_file(L"cut", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        for (int k = 0; k < 9000; k++)
            data[k] = (char)('A' + k % 53);

        write_at(h, 0, data, sizes[i].small + 50);
        set_size(h, sizes[i].small);
        FlushFileBuffers(h);
        write_at(h, 0, data, sizes[i].longer);
        set_size(h, sizes[i].cut);
        GetFileSizeEx(h, &size);

        if (size.QuadPart != sizes[i].cut)
            report("of %lu bytes, then %lu, cut to %lu: it has %lld", sizes[i].small, sizes[i].longer, sizes[i].cut,
                   size.QuadPart);
        else if (!has_at(h, 0, data, sizes[i].cut))
            report("cut to %lu bytes it has other contents", sizes[i].cut);

        // the part that was cut off mustn't reappear
        set_size(h, 9000);
        memset(data + sizes[i].cut, 0, 9000 - sizes[i].cut);

        if (!has_at(h, 0, data, 9000))
            report("cut to %lu bytes and made longer again it has other contents", sizes[i].cut);

        CloseHandle(h);
        DeleteFileW(get_path(L"cut"));
    }
}

// Allocates less than a file has, which truncates it. SetEndOfFile also does this after it has set
// the size, so if the file has grown in between it has to end up with the right size as well.
void check_allocating_less(void) {
    static const DWORD sizes[] = { 89999, 28542, 28672, 4097, 100, 0 };

    for (int i = 0; i < (int)ARRAYSIZE(sizes); i++) {
        FILE_ALLOCATION_INFO space = { .AllocationSize.QuadPart = sizes[i] };
        LARGE_INTEGER size = { 0 };
        HANDLE h = open_file(L"less", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

        set_size(h, 90000);

        if (!SetFileInformationByHandle(h, FileAllocationInfo, &space, sizeof(space)))
            report("allocating %lu bytes: error %lu", sizes[i], GetLastError());

        GetFileSizeEx(h, &size);

        if (size.QuadPart != sizes[i])
            report("with %lu bytes allocated it has %lld", sizes[i], size.QuadPart);

        CloseHandle(h);
        DeleteFileW(get_path(L"less"));
    }
}

// The same as above for allocating space for a stream.
void check_space_allocated_for_a_stream(void) {
    static const ULONG dispositions[] = { FILE_CREATE, FILE_OVERWRITE_IF };
    FILE_ALLOCATION_INFO more = { .AllocationSize.QuadPart = 5000 };

    make_file(L"has space", "contents");

    for (int i = 0; i < 2; i++) {
        HANDLE h = create_allocated(L"has space:stream", 100, dispositions[i]);
        LARGE_INTEGER size;

        if (h == INVALID_HANDLE_VALUE)
            continue;

        if (GetFileSizeEx(h, &size) && size.QuadPart != 0)
            report("%s with 100 bytes allocated its size is %lld", i ? "overwritten" : "created", size.QuadPart);

        write_at(h, 0, "beginning", 9);

        if (!SetFileInformationByHandle(h, FileAllocationInfo, &more, sizeof(more)))
            report("allocating 5000 bytes: error %lu", GetLastError());

        if (GetFileSizeEx(h, &size) && size.QuadPart != 9)
            report("with 5000 bytes allocated its size is %lld", size.QuadPart);

        CloseHandle(h);

        if (!has_content(L"has space:stream", "beginning"))
            report("it has other contents");
    }

    DeleteFileW(get_path(L"has space"));
}

// For a directory, the right to add files is the same as the right to write data to a file.
void check_size_of_a_folder(void) {
    static const ULONG classes[] = { 19, 20, 39 }; // FileAllocation-, FileEndOfFile- and FileValidDataLengthInformation
    LARGE_INTEGER size = { 0 };
    IO_STATUS_BLOCK iosb;
    DWORD n;
    HANDLE h;

    CreateDirectoryW(get_path(L"sized"), NULL);
    make_file(L"sized\\inside", "x");

    h = open_file(L"sized", FILE_WRITE_DATA | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    for (int i = 0; i < 3; i++) {
        NTSTATUS st = NtSetInformationFile(h, &iosb, &size, sizeof(size), (FILE_INFORMATION_CLASS)classes[i]);

        if (st >= 0)
            report("class %lu set a folder's size", classes[i]);
    }

    if (WriteFile(h, "x", 1, &n, NULL))
        report("writing to a folder worked");

    CloseHandle(h);

    if (RemoveDirectoryW(get_path(L"sized")))
        report("a folder with a file in it was deleted");

    if (!has_content(L"sized\\inside", "x"))
        report("the file in it isn't what it was");

    DeleteFileW(get_path(L"sized\\inside"));
    RemoveDirectoryW(get_path(L"sized"));
}
