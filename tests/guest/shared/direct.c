// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Threads read and write the same file with and without the cache. A driver wants to do unbuffered
// requests in parallel, without looking for unsaved data in the cache each time. So it has to know
// when there can't be any, and to discard cached pages that have become old (F56).
//
// The file is never mapped for writing, as drivers may then stop doing any of this. Every few
// hundred milliseconds the threads change to other kinds of requests, for instance to only
// unbuffered ones after there have been cached writes.

#include "shared.h"

#define PAGE 4096u
#define PAGES 4096u
#define THREADS 6u
#define AT_ONCE 32u
#define WORDS (PAGE / sizeof(uint32_t))
#define PHASE_MS 150

enum { CACHED_WRITE, SMALL_WRITE, DIRECT_WRITE, CACHED_READ, DIRECT_READ, MAPPED_READ, KINDS };

static const char* const names[KINDS] = { "cached write", "small cached write", "unbuffered write",
                                          "cached read", "unbuffered read", "mapped read" };

// Each thread has pages of its own, which lie between those of the others.
typedef struct {
    const wchar_t* path;
    HANDLE cached, direct;
    HANDLE events[AT_ONCE];
    uint64_t random;
    uint32_t number;
    uint8_t* buf;
    uint32_t (*model)[WORDS]; // indexed by page / THREADS
    uint64_t done[KINDS];
} worker;

static volatile LONG allowed = (1 << KINDS) - 1;
static volatile LONG stop;

static HANDLE open_file(const wchar_t* path, DWORD access, DWORD flags) {
    HANDLE h = CreateFileW(path, access, SHARE_ALL, NULL, OPEN_EXISTING, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("opening the file");

    return h;
}

static void compare(const worker* w, uint32_t slot, const void* got, const char* what) {
    const uint32_t *want = w->model[slot], *data = got;

    for (uint32_t i = 0; i < WORDS; i++) {
        if (data[i] == want[i])
            continue;

        printf("DIRECT_FAIL %s by thread %u: page %u, byte %u has %08x instead of %08x\n", what, w->number,
               slot * THREADS + w->number, i * 4, data[i], want[i]);
        exit(1);
    }
}

static void renew(worker* w, uint32_t slot, uint32_t first, uint32_t count) {
    for (uint32_t i = first; i < first + count; i++)
        w->model[slot][i] = next_random(&w->random);
}

// Sends requests for several of the thread's pages at once, all of them different.
static void direct_requests(worker* w, uint32_t slot, bool write) {
    uint32_t count = next_random(&w->random) % 2 ? 1 : 1 + next_random(&w->random) % AT_ONCE;
    OVERLAPPED requests[AT_ONCE] = { 0 };

    for (uint32_t i = 0; i < count; i++) {
        uint32_t s = (slot + i * 7) % (PAGES / THREADS);
        uint8_t* buf = w->buf + i * PAGE;
        BOOL ok;

        if (write) {
            renew(w, s, 0, WORDS);
            memcpy(buf, w->model[s], PAGE);
        }

        requests[i].Offset = (s * THREADS + w->number) * PAGE;
        requests[i].hEvent = w->events[i];
        ok = write ? WriteFile(w->direct, buf, PAGE, NULL, &requests[i]) : ReadFile(w->direct, buf, PAGE, NULL, &requests[i]);

        if (!ok && GetLastError() != ERROR_IO_PENDING)
            die("sending an unbuffered request");
    }

    for (uint32_t i = 0; i < count; i++) {
        DWORD size;

        if (!GetOverlappedResult(w->direct, &requests[i], &size, TRUE) || size != PAGE)
            die("an unbuffered request");

        if (!write)
            compare(w, (slot + i * 7) % (PAGES / THREADS), w->buf + i * PAGE, names[DIRECT_READ]);
    }
}

static void mapped_read(worker* w, uint32_t slot, uint64_t offset) {
    HANDLE section = CreateFileMappingW(w->cached, NULL, PAGE_READONLY, 0, 0, NULL);
    const uint8_t* view = section ? MapViewOfFile(section, FILE_MAP_READ, 0, 0, 0) : NULL;

    if (!view)
        die("mapping the file");

    compare(w, slot, view + offset, names[MAPPED_READ]);
    UnmapViewOfFile(view);
    CloseHandle(section);
}

static void do_request(worker* w, uint32_t kind) {
    uint32_t slot = next_random(&w->random) % (PAGES / THREADS), first, count;
    uint64_t offset = (uint64_t)(slot * THREADS + w->number) * PAGE;

    switch (kind) {
        case CACHED_WRITE:
            renew(w, slot, 0, WORDS);
            write_exactly(w->cached, offset, w->model[slot], PAGE, names[kind]);
            break;
        case SMALL_WRITE:
            first = next_random(&w->random) % WORDS;
            count = 1 + next_random(&w->random) % (WORDS - first);
            renew(w, slot, first, count);
            write_exactly(w->cached, offset + first * 4, &w->model[slot][first], count * 4, names[kind]);
            break;
        case CACHED_READ:
            read_exactly(w->cached, offset, w->buf, PAGE, names[kind]);
            compare(w, slot, w->buf, names[kind]);
            break;
        case DIRECT_WRITE:
        case DIRECT_READ:
            direct_requests(w, slot, kind == DIRECT_WRITE);
            break;
        case MAPPED_READ:
            mapped_read(w, slot, offset);
            break;
    }

    w->done[kind]++;
}

static DWORD WINAPI work(void* arg) {
    worker* w = arg;

    while (!stop) {
        uint32_t kind = next_random(&w->random) % KINDS;

        if (allowed & 1 << kind)
            do_request(w, kind);
    }

    return 0;
}

// Everything has to be the same for new handles too.
static void check_all(worker* workers, const wchar_t* path, DWORD flags, const char* what) {
    HANDLE h = open_file(path, GENERIC_READ, flags);

    for (uint32_t page = 0; page < PAGES / THREADS * THREADS; page++) {
        worker* w = &workers[page % THREADS];

        read_exactly(h, (uint64_t)page * PAGE, w->buf, PAGE, what);
        compare(w, page / THREADS, w->buf, what);
    }

    CloseHandle(h);
}

static void prepare(worker* w, uint32_t number, const wchar_t* path, uint64_t seed) {
    w->path = path;
    w->number = number;
    w->random = mix(seed + number + 1) | 1;
    w->cached = open_file(path, GENERIC_READ | GENERIC_WRITE, 0);
    w->direct = open_file(path, GENERIC_READ | GENERIC_WRITE, FILE_FLAG_NO_BUFFERING | FILE_FLAG_OVERLAPPED);
    w->buf = VirtualAlloc(NULL, AT_ONCE * PAGE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    w->model = calloc(PAGES / THREADS, sizeof(*w->model));

    if (!w->buf || !w->model)
        die("allocating memory");

    for (uint32_t i = 0; i < AT_ONCE; i++) {
        w->events[i] = CreateEventW(NULL, TRUE, FALSE, NULL);

        if (!w->events[i])
            die("creating an event");
    }
}

int run_direct(int argc, wchar_t** argv) {
    static worker workers[THREADS];
    uint64_t seed = _wcstoui64(argv[2], NULL, 10), random = mix(seed + 99) | 1;
    ULONGLONG end = GetTickCount64() + _wtoi(argv[1]) * 1000ull;
    HANDLE threads[THREADS], file = CreateFileW(argv[0], GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);

    if (file == INVALID_HANDLE_VALUE)
        die("creating the file");

    set_size(file, (uint64_t)PAGES * PAGE);
    CloseHandle(file);

    for (uint32_t i = 0; i < THREADS; i++) {
        prepare(&workers[i], i, argv[0], seed);
        threads[i] = CreateThread(NULL, 0, work, &workers[i], 0, NULL);

        if (!threads[i])
            die("starting a thread");
    }

    // There's always something to read with. Every other phase has only unbuffered requests, after
    // which the cache has to be out of date.
    for (uint32_t phase = 0; GetTickCount64() < end; phase++) {
        if (phase % 2)
            allowed = 1 << DIRECT_READ | 1 << DIRECT_WRITE;
        else
            allowed = 1 << (next_random(&random) % 2 ? CACHED_READ : MAPPED_READ) | next_random(&random) % (1 << KINDS);

        Sleep(PHASE_MS);
    }

    stop = 1;
    WaitForMultipleObjects(THREADS, threads, TRUE, INFINITE);

    check_all(workers, argv[0], 0, "cached read at the end");
    check_all(workers, argv[0], FILE_FLAG_NO_BUFFERING, "unbuffered read at the end");
    printf("DIRECT_OK");

    for (uint32_t kind = 0; kind < KINDS; kind++) {
        uint64_t count = 0;

        for (uint32_t i = 0; i < THREADS; i++)
            count += workers[i].done[kind];

        printf(", %llu x %s", (unsigned long long)count, names[kind]);
    }

    printf("\n");

    return 0;
}
