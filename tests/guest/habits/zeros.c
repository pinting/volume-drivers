// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for zeroing ranges and for sparse files.

#include "habits.h"

// Zeroes a range too large for 32 bits. None of the old data can remain in the cache.
void check_zero_a_long_range(void) {
    static const uint64_t at[] = { 0, 1ull << 30, 4097ull * MB, 4600ull * MB, 5000ull * MB };
    static char old[4096], none[4096];
    HANDLE h = open_file(L"zeros", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    DWORD n;

    memset(old, 'x', sizeof(old));

    if (!DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL))
        report("FSCTL_SET_SPARSE: error %lu", GetLastError());

    for (size_t i = 0; i < ARRAYSIZE(at); i++) {
        write_at(h, at[i], old, sizeof(old));

        if (!has_at(h, at[i], old, sizeof(old)))
            report("%llu MB doesn't hold what was written", (at[i] / MB));
    }

    if (!zero_range(h, 0, 4900ull * MB))
        report("FSCTL_SET_ZERO_DATA: error %lu", GetLastError());

    for (size_t i = 0; i < ARRAYSIZE(at); i++)
        if (!has_at(h, at[i], at[i] < 4900ull * MB ? none : old, sizeof(old)))
            report("%llu MB holds the wrong data", (at[i] / MB));

    CloseHandle(h);
    DeleteFileW(get_path(L"zeros"));
}

// Zeroing a range that is mapped either gets refused, or shows zeroes to everybody.
void check_zero_a_mapped_range(void) {
    static char old[4096], none[4096];
    HANDLE h = open_file(L"mapped", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0), map;
    volatile char* view;

    memset(old, 'x', sizeof(old));

    for (unsigned i = 0; i < 64; i++)
        write_at(h, i * 4096ull, old, sizeof(old));

    map = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    view = map ? MapViewOfFile(map, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view) {
        report("mapping the file: error %lu", GetLastError());
        CloseHandle(h);

        return;
    }

    if (view[8 * 4096] != 'x' || view[20 * 4096] != 'x')
        report("the view doesn't show the file");

    if (zero_range(h, 4 * 4096, 16 * 4096)) {
        if (view[8 * 4096])
            report("the view shows the old data");

        if (!has_at(h, 8 * 4096, none, sizeof(none)))
            report("a read gets the old data");

        view[8 * 4096 + 1] = 'y';
    } else if (GetLastError() != ERROR_USER_MAPPED_FILE)
        report("FSCTL_SET_ZERO_DATA: error %lu", GetLastError());

    view[20 * 4096] = 'z';

    FlushViewOfFile((const void*)view, 0);
    UnmapViewOfFile((const void*)view);
    CloseHandle(map);
    CloseHandle(h);

    h = open_file(L"mapped", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);

    CloseHandle(h);
}

// Gets the ranges one at a time, each starting from the end of the previous one. Returns which of
// the pages at the given offsets they contain, as a bitmask.
static unsigned find_in_ranges(HANDLE h, uint64_t file_size, const uint64_t* offsets, size_t count) {
    FILE_ALLOCATED_RANGE_BUFFER question = { .Length.QuadPart = (LONGLONG)file_size }, range;
    unsigned seen = 0;

    for (int round = 0; round < 100; round++) {
        LONGLONG end;
        DWORD size;
        bool all = DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &question, sizeof(question), &range, sizeof(range),
                                   &size, NULL);

        if (!all && GetLastError() != ERROR_MORE_DATA) {
            report("FSCTL_QUERY_ALLOCATED_RANGES: error %lu", GetLastError());

            break;
        }

        if (!size)
            break;

        end = range.FileOffset.QuadPart + range.Length.QuadPart;

        for (size_t i = 0; i < count; i++)
            if (range.FileOffset.QuadPart <= (LONGLONG)offsets[i] && end >= (LONGLONG)offsets[i] + 4096)
                seen |= 1u << i;

        if (all)
            break;

        question.FileOffset.QuadPart = end;
        question.Length.QuadPart = (LONGLONG)file_size - end;
    }

    return seen;
}

// These ranges are used for copying sparse files, so they have to contain all data, including
// what's only in the cache.
void check_ranges_of_a_sparse_file(void) {
    static const uint64_t offsets[] = { 0, 10 * MB, 30 * MB, 31 * MB, 50 * MB };
    HANDLE h = open_file(L"sparse", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    FILE_ALLOCATED_RANGE_BUFFER hole = { .FileOffset.QuadPart = 20 * MB, .Length.QuadPart = 5 * MB }, range;
    static char page[4096];
    unsigned seen;
    DWORD size;

    DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &size, NULL);
    set_size(h, 64 * MB);
    memset(page, 's', sizeof(page));

    for (size_t i = 0; i < ARRAYSIZE(offsets); i++)
        write_at(h, offsets[i], page, sizeof(page));

    seen = find_in_ranges(h, 64 * MB, offsets, ARRAYSIZE(offsets));

    if (seen != 31)
        report("the ranges leave out data (seen %x of 1f)", seen);

    // it only returns what's within the range
    if (!DeviceIoControl(h, FSCTL_QUERY_ALLOCATED_RANGES, &hole, sizeof(hole), &range, sizeof(range), &size, NULL) ||
        size)
        report("a hole has ranges (error %lu, %lu bytes)", GetLastError(), size);

    CloseHandle(h);
}

typedef struct {
    DWORD size;
    uint64_t from, to;
    bool compressed;
} zero_case;

static void check_zero_case(int number, const zero_case* z, char* data) {
    HANDLE h = open_file(L"past the end", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    USHORT format = COMPRESSION_FORMAT_DEFAULT;
    LARGE_INTEGER size = { 0 };
    DWORD n;

    if (z->compressed)
        DeviceIoControl(h, FSCTL_SET_COMPRESSION, &format, sizeof(format), NULL, 0, &n, NULL);

    DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL);
    memset(data, 'z', z->size);
    write_at(h, 0, data, z->size);
    FlushFileBuffers(h);

    if (!zero_range(h, z->from, z->to))
        report("case %d: error %lu", number, GetLastError());

    memset(data + z->from, 0, z->size - (size_t)z->from);

    if (!GetFileSizeEx(h, &size) || size.QuadPart != z->size)
        report("case %d: the file has %lld bytes", number, size.QuadPart);
    else if (!has_at(h, 0, data, z->size))
        report("case %d: other contents", number);

    // the part after the old end has to be zeroes
    set_size(h, z->size + 20000);
    memset(data, 0, 20000);

    if (!has_at(h, z->size, data, 20000))
        report("case %d: no zeros behind the old end", number);

    CloseHandle(h);
}

// Zeroing never goes beyond the end of the file or changes its size.
void check_zero_past_the_end(void) {
    static const zero_case cases[] = {
        { 100, 50, 16 * MB, false },
        { 100, 0, 100, false },
        { 5000, 4500, 1ull << 40, false },
        { 3 * MB + 100, 3 * MB + 10, 3 * MB + 300000, false },
        { 3 * MB + 100, 12345, 1ull << 33, false },
        { 200100, 200000, 700000, true },
        { 200100, 70000, 200100, true },
    };

    char* data = malloc(3 * MB + 100);

    for (size_t i = 0; i < ARRAYSIZE(cases); i++)
        check_zero_case((int)i, &cases[i], data);

    free(data);
}

// Zeroing is a write, so it fails if another handle has locked some of the range. The handle with the lock
// can still do it.
void check_zero_a_locked_range(void) {
    HANDLE owner = open_file(L"locked", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    HANDLE other = open_file(L"locked", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    fill_pages(owner, 32, 'l');

    if (!LockFile(owner, 8 * 4096 + 10, 0, 100, 0))
        report("LockFile: error %lu", GetLastError());

    if (zero_range(other, 4 * 4096, 16 * 4096))
        report("a range that another handle has locked was zeroed");
    else if (GetLastError() != ERROR_LOCK_VIOLATION)
        report("locked by another handle: error %lu", GetLastError());
    else
        check_pages(owner, 0, 32, 'l', "the file after a refused request");

    if (!zero_range(other, 16 * 4096, 20 * 4096))
        report("behind the locked range: error %lu", GetLastError());

    if (!zero_range(owner, 4 * 4096, 16 * 4096))
        report("locked by the same handle: error %lu", GetLastError());

    check_pages(owner, 4, 20, 0, "the zeroed range");
    CloseHandle(other);
    CloseHandle(owner);
}
