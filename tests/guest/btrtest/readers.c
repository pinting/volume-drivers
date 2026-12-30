// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Reads a file past the cache with many threads, while the disks below it come and go.

#include "btrtest.h"

#define FILE_SIZE (32 * 1024 * 1024)
#define LARGEST_READ (64 * SECTOR)
#define MOST_THREADS 63
#define WRITTEN_SIZE (8 * 1024 * 1024)

static const wchar_t* readers_path;
static volatile LONG readers_end, num_reads, num_writes, num_failed, num_wrong;

// Every eighth byte says where it is. In half of the file each sector is an extent of its own, so that some
// reads have to be put together from many pieces.
static void make_file(void) {
    uint64_t* p = VirtualAlloc(NULL, FILE_SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    HANDLE h = CreateFileW(readers_path, GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);

    if (!p || h == INVALID_HANDLE_VALUE)
        die("making the file");

    for (uint64_t i = 0; i < FILE_SIZE / sizeof(uint64_t); i++)
        p[i] = i * sizeof(uint64_t) + 1;

    if (!write_at(h, 0, (uint8_t*)p, FILE_SIZE))
        die("writing the file");

    for (uint32_t at = 0; at < FILE_SIZE / 2; at += 2 * SECTOR) {
        if (!write_at(h, at, (uint8_t*)p + at, SECTOR))
            die("writing the file in pieces");
    }

    if (!FlushFileBuffers(h))
        die("flushing the file");

    CloseHandle(h);
    VirtualFree(p, 0, MEM_RELEASE);
}

static DWORD WINAPI read_on(void* arg) {
    uint64_t state = (uintptr_t)arg + 1;
    uint8_t* p = VirtualAlloc(NULL, LARGEST_READ, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    HANDLE h = CreateFileW(readers_path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

    if (!p || h == INVALID_HANDLE_VALUE)
        die("opening the file for reading");

    while (!readers_end) {
        // Without a break the USB controller's driver always has something to do on a fast computer. It then
        // never leaves its CPU to anybody else, and the whole system stands still.
        Sleep(1);

        uint32_t n = (draw_below(&state, 4) ? 1 : 1 + draw_below(&state, LARGEST_READ / SECTOR)) * SECTOR;
        uint64_t at = (uint64_t)draw_below(&state, (FILE_SIZE - n) / SECTOR + 1) * SECTOR;
        bool wrong = false;
        DWORD got;

        if (!read_at(h, at, p, n, &got) || got != n) {
            if (InterlockedIncrement(&num_failed) <= 5)
                printf("reading %u bytes at %llu: error %lu\n", n, (unsigned long long)at, GetLastError());

            continue;
        }

        for (uint32_t i = 0; i < n; i += sizeof(uint64_t))
            wrong |= *(uint64_t*)(p + i) != at + i + 1;

        if (wrong)
            InterlockedIncrement(&num_wrong);

        InterlockedIncrement(&num_reads);
    }

    CloseHandle(h);

    return 0;
}

// Overwrites single sectors of a file, each time waiting until they're on disk, and reads all of it at the end.
static DWORD WINAPI write_on(void* path) {
    static uint32_t last[WRITTEN_SIZE / SECTOR];
    uint64_t state = 77;
    uint32_t* p = VirtualAlloc(NULL, SECTOR, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING | FILE_FLAG_WRITE_THROUGH, NULL);
    DWORD got;

    if (!p || h == INVALID_HANDLE_VALUE)
        die("opening the file for writing");

    for (uint32_t n = 1; !readers_end; n++) {
        uint32_t i = draw_below(&state, WRITTEN_SIZE / SECTOR);

        for (uint32_t j = 0; j < SECTOR / sizeof(uint32_t); j++)
            p[j] = n;

        if (write_at(h, (uint64_t)i * SECTOR, (uint8_t*)p, SECTOR)) {
            last[i] = n;
            InterlockedIncrement(&num_writes);
        } else if (InterlockedIncrement(&num_failed) <= 5)
            printf("writing sector %u: error %lu\n", i, GetLastError());
    }

    for (uint32_t i = 0; i < WRITTEN_SIZE / SECTOR; i++) {
        if (last[i] && (!read_at(h, (uint64_t)i * SECTOR, (uint8_t*)p, SECTOR, &got) || p[0] != last[i] || p[SECTOR / sizeof(uint32_t) - 1] != last[i]))
            InterlockedIncrement(&num_wrong);
    }

    CloseHandle(h);

    return 0;
}

int run_readers(int argc, wchar_t** argv) {
    HANDLE threads[MOST_THREADS + 1];
    int n = _wtoi(argv[1]), all = n;

    if (n < 1 || n > MOST_THREADS)
        return 1;

    readers_path = argv[0];
    make_file();

    for (int i = 0; i < n; i++)
        threads[i] = CreateThread(NULL, 0, read_on, (void*)(uintptr_t)i, 0, NULL);

    if (argc > 3)
        threads[all++] = CreateThread(NULL, 0, write_on, argv[3], 0, NULL);

    while (GetFileAttributesW(argv[2]) == INVALID_FILE_ATTRIBUTES) {
        printf("READING %ld\n", num_reads);
        fflush(stdout);
        Sleep(500);
    }

    readers_end = 1;
    WaitForMultipleObjects((DWORD)all, threads, TRUE, INFINITE);
    printf("READERS reads=%ld writes=%ld failed=%ld wrong=%ld\n", num_reads, num_writes, num_failed, num_wrong);

    if (num_failed || num_wrong)
        return 2;

    printf("READERS_OK\n");

    return 0;
}
