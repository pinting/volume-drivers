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

char buffered_waits[200]; // how the times of the single writes are spread

// Shows if a program has to wait now and then, or if all of its writes are slow.
static void describe_waits(const double* times, uint32_t count) {
    static const double limits[] = { 0.0003, 0.0005, 0.001, 0.003, 0.01, 1000 };
    int length = 0;

    for (int i = 0; i < 6; i++) {
        double from = i ? limits[i - 1] : 0, sum = 0;
        uint32_t number = 0;

        for (uint32_t j = 0; j < count; j++) {
            if (times[j] >= from && times[j] < limits[i]) {
                number++;
                sum += times[j];
            }
        }

        length += snprintf(buffered_waits + length, sizeof(buffered_waits) - (size_t)length, " %.1fms+: %lu/%.0fms", from * 1000,
                           (unsigned long)number, sum * 1000);
    }
}

double write_buffered(const wchar_t* path, uint64_t size) {
    static uint8_t data[LARGE_BLOCK];
    static double times[BUFFERED_HUGE_SIZE / LARGE_BLOCK];
    double start, last;
    HANDLE h;

    fill_pattern(data, sizeof(data), 0x55AA55AA11223344ull);

    start = get_seconds();
    h = open_buffered(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL);
    buffered_parts[0] = get_seconds() - start;

    last = get_seconds();

    for (uint64_t offset = 0; offset < size; offset += LARGE_BLOCK) {
        double now;
        DWORD done;

        if (!WriteFile(h, data, LARGE_BLOCK, &done, NULL) || done != LARGE_BLOCK)
            fail("WriteFile (buffered)");

        now = get_seconds();
        times[offset / LARGE_BLOCK] = now - last;
        last = now;
    }

    buffered_parts[1] = get_seconds() - start - buffered_parts[0];

    if (!FlushFileBuffers(h))
        fail("FlushFileBuffers (buffered)");

    buffered_parts[2] = get_seconds() - start - buffered_parts[0] - buffered_parts[1];

    CloseHandle(h);
    start = get_seconds() - start;
    describe_waits(times, (uint32_t)(size / LARGE_BLOCK));

    return start;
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
