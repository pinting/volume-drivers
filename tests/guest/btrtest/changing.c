// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests buffers that a driver shouldn't make assumptions about, i.e. ones that change while they're
// being written, and unaligned ones.

#include "btrtest.h"

#define CHANGING_SIZE (64 * SECTOR)
#define CHANGING_BLOCKS 256

static uint8_t* changing;
static volatile LONG changing_ends;

static DWORD WINAPI change(void* arg) {
    uint64_t* p = (uint64_t*)changing;

    (void)arg;

    for (uint64_t n = 1; !changing_ends; n++) {
        for (uint32_t i = 0; i < CHANGING_SIZE / sizeof(uint64_t); i += 64)
            *(volatile uint64_t*)(p + i) = n;
    }

    return 0;
}

static uint32_t count_unreadable(const wchar_t* path) {
    uint8_t* p = VirtualAlloc(NULL, SECTOR, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    HANDLE h = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);
    uint32_t bad = 0;
    DWORD got;

    if (h == INVALID_HANDLE_VALUE)
        die("opening it again");

    for (uint64_t at = 0; at < (uint64_t)CHANGING_BLOCKS * CHANGING_SIZE; at += SECTOR) {
        if (!read_at(h, at, p, SECTOR, &got) || got != SECTOR) {
            if (bad++ < 5)
                printf("at %llu: error %lu, got %lu\n", (unsigned long long)at, GetLastError(), got);
        }
    }

    CloseHandle(h);
    VirtualFree(p, 0, MEM_RELEASE);

    return bad;
}

// If the buffer changes, there's no telling what ends up in the file, but it has to be readable.
int run_changing(int argc, wchar_t** argv) {
    HANDLE h, thread;
    uint32_t errors = 0;

    (void)argc;

    changing = VirtualAlloc(NULL, CHANGING_SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    h = CreateFileW(argv[0], GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);

    if (!changing || h == INVALID_HANDLE_VALUE)
        die("making the file");

    thread = CreateThread(NULL, 0, change, NULL, 0, NULL);

    for (int pass = 0; pass < 4; pass++) {
        for (uint64_t i = 0; i < CHANGING_BLOCKS; i++) {
            if (!write_at(h, i * CHANGING_SIZE, changing, CHANGING_SIZE))
                errors++;
        }
    }

    changing_ends = 1;
    WaitForSingleObject(thread, INFINITE);
    CloseHandle(h);

    printf("CHANGING write_errors=%u unreadable=%u\nCHANGING_OK\n", errors, count_unreadable(argv[0]));

    return 0;
}

// Does uncached reads and writes using buffers that start in the middle of a page.
int run_unaligned(int argc, wchar_t** argv) {
    static const uint32_t shifts[] = { 0, 512, 1024, 2048, 3584 };
    const uint32_t size = 768 * 1024;
    uint8_t* p = VirtualAlloc(NULL, size + SECTOR, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    uint8_t* right = VirtualAlloc(NULL, size, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    HANDLE h = CreateFileW(argv[0], GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);
    uint32_t wrong = 0, failed = 0;

    (void)argc;

    if (!p || !right || h == INVALID_HANDLE_VALUE)
        die("making the file");

    for (uint32_t from = 0; from < ARRAYSIZE(shifts); from++) {
        fill_blocks(right, size, from + 1, true);
        memcpy(p + shifts[from], right, size);

        if (!write_at(h, SECTOR, p + shifts[from], size))
            die("writing");

        for (uint32_t to = 0; to < ARRAYSIZE(shifts); to++) {
            DWORD got;

            memset(p, 0, size + SECTOR);

            if (!read_at(h, SECTOR, p + shifts[to], size, &got) || got != size)
                failed++;
            else if (memcmp(p + shifts[to], right, size))
                wrong++;
        }
    }

    CloseHandle(h);
    printf("UNALIGNED failed=%u wrong=%u\nUNALIGNED_OK\n", failed, wrong);

    return 0;
}
