// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Threads that open, read and close files, whatever happens to these.

#include "shared.h"

#define AT_ONCE 24

typedef struct {
    const wchar_t* dir;
    uint32_t files;
    uint64_t random;
    ULONGLONG end;
    // Eager threads read immediately. The others wait until the disk is gone. This way, the first
    // cached reads for these files, and possibly for the volume, happen while it's being removed.
    bool eager;
} reader;

// Opens some of the files, the first of them also unbuffered. Returns how many of them exist.
static uint32_t open_files(reader* r, HANDLE* handles, HANDLE* unbuffered) {
    uint32_t count = 0;

    *unbuffered = INVALID_HANDLE_VALUE;

    for (uint32_t i = 0; i < AT_ONCE; i++) {
        wchar_t path[MAX_PATH];
        HANDLE h;

        swprintf(path, MAX_PATH, L"%ls\\f%u", r->dir, next_random(&r->random) % r->files);

        h = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

        if (h == INVALID_HANDLE_VALUE)
            continue;

        if (!count)
            *unbuffered = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

        handles[count++] = h;
    }

    return count;
}

static void wait_for_removal(const reader* r, HANDLE unbuffered, void* buf) {
    DWORD got;

    while (GetTickCount64() < r->end && ReadFile(unbuffered, buf, 4096, &got, &(OVERLAPPED){ 0 }))
        Sleep(1);
}

static DWORD WINAPI run_reader(void* p) {
    reader* r = p;
    void* buf = VirtualAlloc(NULL, 4096, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE); // this is aligned

    while (buf && GetTickCount64() < r->end) {
        HANDLE handles[AT_ONCE], unbuffered;
        uint32_t count = open_files(r, handles, &unbuffered);
        DWORD got;

        if (!r->eager && unbuffered != INVALID_HANDLE_VALUE)
            wait_for_removal(r, unbuffered, buf);

        for (uint32_t i = 0; i < count; i++) {
            ReadFile(handles[i], buf, 4096, &got, NULL);
            CloseHandle(handles[i]);

            if (!r->eager)
                Sleep(next_random(&r->random) % 4);
        }

        if (unbuffered != INVALID_HANDLE_VALUE)
            CloseHandle(unbuffered);

        if (!count)
            Sleep(1); // the disk isn't there, either not yet or no longer
    }

    return 0;
}

int run_readers(int argc, wchar_t** argv) {
    static reader readers[MAX_THREADS];
    uint32_t threads = min(wcstoul(argv[2], NULL, 10), MAX_THREADS);
    ULONGLONG end = GetTickCount64() + wcstoul(argv[3], NULL, 10) * 1000ULL;
    HANDLE handles[MAX_THREADS];

    for (uint32_t i = 0; i < threads; i++) {
        readers[i] = (reader){
            .dir = argv[0],
            .files = wcstoul(argv[1], NULL, 10),
            .random = mix(i + 1),
            .end = end,
            .eager = i % 2 == 1,
        };

        handles[i] = CreateThread(NULL, 0, run_reader, &readers[i], 0, NULL);

        if (!handles[i])
            die("starting a thread");
    }

    WaitForMultipleObjects(threads, handles, TRUE, INFINITE);

    return 0;
}
