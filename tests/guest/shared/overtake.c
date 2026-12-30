// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// A program overwrites a file with unbuffered requests while another one starts to read it through
// the cache or a mapping, like a virus scanner does. The read may still get the old data, but once
// the writes are done nobody may see it any more.

#include "shared.h"

#define FILE_SIZE (2u << 20)
#define REQUEST (64u << 10)
#define REQUESTS (FILE_SIZE / REQUEST)
#define PAGE 4096u

typedef struct {
    const wchar_t* path;
    HANDLE file, start, done;
    uint64_t random;
    volatile bool mapped, stop;
    uint8_t* buf;
} reader;

static void fill(uint8_t* buf, uint32_t round, uint32_t version) {
    for (uint32_t i = 0; i < FILE_SIZE / sizeof(uint32_t); i++)
        ((uint32_t*)buf)[i] = round * 2654435761u + version * 40503u + i;
}

// Sends all requests at once, and tells the reader to start after some of them.
static void overwrite(HANDLE file, const uint8_t* buf, HANDLE start, uint32_t start_after) {
    OVERLAPPED requests[REQUESTS] = { 0 };

    for (uint32_t i = 0; i < REQUESTS; i++) {
        requests[i].Offset = i * REQUEST;
        requests[i].hEvent = CreateEventW(NULL, TRUE, FALSE, NULL);

        if (start && i == start_after)
            SetEvent(start);

        if (!WriteFile(file, buf + i * REQUEST, REQUEST, NULL, &requests[i]) && GetLastError() != ERROR_IO_PENDING)
            die("sending an unbuffered write");
    }

    for (uint32_t i = 0; i < REQUESTS; i++) {
        DWORD written;

        if (!GetOverlappedResult(file, &requests[i], &written, TRUE) || written != REQUEST)
            die("an unbuffered write");

        CloseHandle(requests[i].hEvent);
    }
}

static void touch_view(const reader* r) {
    HANDLE section = CreateFileMappingW(r->file, NULL, PAGE_READONLY, 0, 0, NULL);
    const volatile uint8_t* view = section ? MapViewOfFile(section, FILE_MAP_READ, 0, 0, 0) : NULL;

    if (!view)
        die("mapping the file");

    for (uint32_t i = 0; i < FILE_SIZE; i += PAGE)
        (void)view[i];

    UnmapViewOfFile((const void*)view);
    CloseHandle(section);
}

static DWORD WINAPI read_meanwhile(void* arg) {
    reader* r = arg;

    for (;;) {
        WaitForSingleObject(r->start, INFINITE);

        if (r->stop)
            return 0;

        uint32_t wait = next_random(&r->random) % 3000;

        for (volatile uint32_t i = 0; i < wait; i++)
            ;

        if (r->mapped)
            touch_view(r);
        else
            read_exactly(r->file, 0, r->buf, FILE_SIZE, "reading meanwhile");

        SetEvent(r->done);
    }
}

static HANDLE open_file(const wchar_t* path, DWORD access, DWORD disposition, DWORD flags) {
    HANDLE file = CreateFileW(path, access, SHARE_ALL, NULL, disposition, flags, NULL);

    if (file == INVALID_HANDLE_VALUE)
        die("opening the file");

    return file;
}

// Returns the number of pages that still have the old data at the end.
static uint32_t run_round(const wchar_t* path, uint32_t round, reader* r, uint8_t* data, uint8_t* back) {
    HANDLE file = open_file(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING | FILE_FLAG_OVERLAPPED);
    uint32_t start_after = next_random(&r->random) % REQUESTS, stale = 0;

    set_size(file, FILE_SIZE);
    fill(data, round, 1);
    overwrite(file, data, NULL, 0);
    fill(data, round, 2);

    r->file = open_file(path, GENERIC_READ, OPEN_EXISTING, 0);
    r->mapped = round % 2;

    overwrite(file, data, r->start, start_after);
    WaitForSingleObject(r->done, INFINITE);
    read_exactly(r->file, 0, back, FILE_SIZE, "reading afterwards");

    for (uint32_t i = 0; i < FILE_SIZE; i += PAGE)
        stale += memcmp(back + i, data + i, PAGE) != 0;

    CloseHandle(r->file);
    CloseHandle(file);
    DeleteFileW(path);

    return stale;
}

int run_overtake(int argc, wchar_t** argv) {
    uint8_t* memory = VirtualAlloc(NULL, 3 * FILE_SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    ULONGLONG end = GetTickCount64() + _wtoi(argv[1]) * 1000ull;
    reader r = { .path = argv[0], .random = mix(_wcstoui64(argv[2], NULL, 10)), .buf = memory };
    uint32_t rounds = 0, bad[2] = { 0 };

    r.start = CreateEventW(NULL, FALSE, FALSE, NULL);
    r.done = CreateEventW(NULL, FALSE, FALSE, NULL);

    HANDLE thread = CreateThread(NULL, 0, read_meanwhile, &r, 0, NULL);

    if (!memory || !r.start || !r.done || !thread)
        die("preparing");

    for (; GetTickCount64() < end; rounds++) {
        uint32_t stale = run_round(argv[0], rounds, &r, memory + FILE_SIZE, memory + 2 * FILE_SIZE);

        if (stale && !bad[rounds % 2]++)
            printf("round %u, %s: %u pages still have the old data\n", rounds, rounds % 2 ? "mapped" : "cached", stale);
    }

    r.stop = true;
    SetEvent(r.start);
    WaitForSingleObject(thread, INFINITE);
    printf("%s %u rounds, old data after %u with a cached read and %u with a mapping\n",
           bad[0] || bad[1] ? "OVERTAKE_FAIL" : "OVERTAKE_OK", rounds, bad[0], bad[1]);

    return bad[0] || bad[1];
}
