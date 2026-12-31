// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Reads a file with many unbuffered requests at once, as databases and benchmarks do. Also reads a
// file that can't be read.

#include "btrtest.h"

#define AT_ONCE         32
#define UNREADABLE_SIZE 0x20000 // one compressed extent

typedef struct {
    OVERLAPPED o;
    bool failed;
} request;

static void read_pages(HANDLE h, request* requests, uint8_t* buf, uint32_t first, uint32_t count) {
    for (uint32_t i = first; i < first + count; i++) {
        requests[i].o.Offset = i * SECTOR;
        requests[i].o.hEvent = CreateEventW(NULL, TRUE, FALSE, NULL);

        if (!ReadFile(h, buf + i * SECTOR, SECTOR, NULL, &requests[i].o) && GetLastError() != ERROR_IO_PENDING)
            requests[i].failed = true;
    }

    for (uint32_t i = first; i < first + count; i++) {
        DWORD got;

        if (!requests[i].failed && (!GetOverlappedResult(h, &requests[i].o, &got, TRUE) || got != SECTOR))
            requests[i].failed = true;

        if (requests[i].failed)
            printf("page %u: error %lu\n", i, GetLastError());

        CloseHandle(requests[i].o.hEvent);
    }
}

int run_overlapped(int argc, wchar_t** argv) {
    HANDLE direct = CreateFileW(argv[0], GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING | FILE_FLAG_OVERLAPPED, NULL);
    HANDLE cached = CreateFileW(argv[0], GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);
    uint32_t pages, failed = 0, different = 0;
    uint8_t *buf, page[SECTOR];
    request* requests;

    if (direct == INVALID_HANDLE_VALUE || cached == INVALID_HANDLE_VALUE)
        die("opening the file");

    pages = GetFileSize(cached, NULL) / SECTOR;
    buf = VirtualAlloc(NULL, (size_t)pages * SECTOR, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    requests = calloc(pages, sizeof(request));

    if (!buf || !requests)
        die("allocating memory");

    for (uint32_t i = 0; i < pages; i += AT_ONCE)
        read_pages(direct, requests, buf, i, min(AT_ONCE, pages - i));

    for (uint32_t i = 0; i < pages; i++) {
        DWORD got;

        if (requests[i].failed)
            failed++;
        else if (!read_at(cached, (uint64_t)i * SECTOR, page, SECTOR, &got) || got != SECTOR || memcmp(page, buf + (size_t)i * SECTOR, SECTOR))
            different++;
    }

    printf("OVERLAPPED pages=%u failed=%u different=%u\nOVERLAPPED_OK\n", pages, failed, different);

    return 0;
}

int run_unreadable(int argc, wchar_t** argv) {
    HANDLE h = CreateFileW(argv[0], GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);
    uint8_t* buf = VirtualAlloc(NULL, UNREADABLE_SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    uint32_t error = 0, changed = 0;
    DWORD got;

    if (h == INVALID_HANDLE_VALUE)
        die("opening the file");

    if (!buf)
        die("allocating memory");

    memset(buf, 0xa5, UNREADABLE_SIZE);

    if (!ReadFile(h, buf, UNREADABLE_SIZE, &got, NULL))
        error = GetLastError();

    for (uint32_t i = 0; i < UNREADABLE_SIZE; i++) {
        if (buf[i] != 0xa5)
            changed++;
    }

    printf("UNREADABLE error=%u changed=%u\nUNREADABLE_OK\n", error, changed);

    return 0;
}
