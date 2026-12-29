// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Buffered sequential I/O.

#include "fsbench.h"

static HANDLE open_buffered(const wchar_t* path, DWORD access, DWORD disposition, DWORD flags) {
    HANDLE h = CreateFileW(path, access, 0, NULL, disposition, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        fail("CreateFile (buffered)");

    return h;
}

double buffered_parts[3]; // times for the last write_buffered: creating the file, writing the data, and flushing it

double write_buffered(const wchar_t* path, uint64_t size) {
    static uint8_t data[LARGE_BLOCK];
    double start;
    HANDLE h;

    fill_pattern(data, sizeof(data), 0x55AA55AA11223344ull);

    start = get_seconds();
    h = open_buffered(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL);
    buffered_parts[0] = get_seconds() - start;

    for (uint64_t offset = 0; offset < size; offset += LARGE_BLOCK) {
        DWORD done;

        if (!WriteFile(h, data, LARGE_BLOCK, &done, NULL) || done != LARGE_BLOCK)
            fail("WriteFile (buffered)");
    }

    buffered_parts[1] = get_seconds() - start - buffered_parts[0];

    if (!FlushFileBuffers(h))
        fail("FlushFileBuffers (buffered)");

    buffered_parts[2] = get_seconds() - start - buffered_parts[0] - buffered_parts[1];

    CloseHandle(h);

    return get_seconds() - start;
}

double read_buffered(const wchar_t* path) {
    static uint8_t data[LARGE_BLOCK];
    double start = get_seconds();
    HANDLE h = open_buffered(path, GENERIC_READ, OPEN_EXISTING, FILE_FLAG_SEQUENTIAL_SCAN);

    for (uint64_t offset = 0; offset < BUFFERED_SIZE; offset += LARGE_BLOCK) {
        DWORD done;

        if (!ReadFile(h, data, LARGE_BLOCK, &done, NULL) || done != LARGE_BLOCK)
            fail("ReadFile (buffered)");
    }

    CloseHandle(h);

    return get_seconds() - start;
}
