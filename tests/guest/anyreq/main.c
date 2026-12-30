// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Sends requests that no sensible program would, for test F45. Any program is able to do this, and
// Windows has to survive it.
//
//     anyreq <directory> <seed> <seconds> [\Device\Name of a control device]...
//     anyreq colon <directory>    creates a subvolume in it that Windows can't open by name
//     anyreq remove <directory>   deletes it and its contents, including names like these
//
// Several threads open files, streams and directories in the directory, as well as its volume and
// the control devices. They send random requests to these, i.e. control codes, information of all
// classes, EAs, security, directory queries, locks, reads and writes. The buffers can be valid,
// missing, too short, read-only, in kernel memory, or get unmapped or changed by another thread during the
// request. Their contents are random as well.
//
// If a request doesn't end despite being cancelled, this prints "STUCK <request>". When finished it
// prints how long the slowest request of each thread took, followed by ANYREQ_DONE.

#include "anyreq.h"

#define PATIENCE 20 // number of seconds without any request ending

const wchar_t* dir;
wchar_t** devices;
int device_count;

static worker workers[THREADS];
static volatile LONG over;

static void count_done(worker* w, LONG requests) {
    LONG64 now = (LONG64)GetTickCount64();

    if (now - w->since > w->longest) {
        w->longest = now - w->since;

        memcpy(w->slowest, w->now, sizeof(w->slowest));
    }

    InterlockedAdd(&w->done, requests);
    InterlockedExchange64(&w->since, now);
}

// Deletes a file that nobody can open any more because of what we did to it, to make room for a new
// one.
static void make_room(const worker* w) {
    if (wcsncmp(w->path, L"\\??\\", 4))
        return;

    SetFileAttributesW(w->path + 4, FILE_ATTRIBUTE_NORMAL);
    DeleteFileW(w->path + 4);
}

static DWORD WINAPI run_worker(void* p) {
    worker* w = p;

    while (!over) {
        target what;
        HANDLE h;

        strcpy(w->now, "open");

        h = open_any(w, &what);

        if (!h) {
            if (!below(w, 8))
                make_room(w);

            count_done(w, 1);

            continue;
        }

        for (uint32_t n = 1 + below(w, 12); n > 0 && !over; n--) {
            send_request(w, h, what);
            count_done(w, 1);
        }

        _snprintf(w->now, sizeof(w->now) - 1, "close of %ls", w->path);
        CloseHandle(h);
        count_done(w, 0);
    }

    return 0;
}

static DWORD WINAPI take_away(void* unused) {
    static const DWORD protections[] = { PAGE_NOACCESS, PAGE_READONLY, PAGE_READWRITE };
    DWORD old;

    for (unsigned n = 0; !over; n++) {
        for (int i = 0; i < THREADS; i++)
            VirtualProtect(workers[i].going, ROOM, protections[n % 3], &old);

        if (n % 16 == 15)
            Sleep(0);
    }

    return 0;
}

// A driver that writes to our memory directly and then reads a length back from it gets something else.
static DWORD WINAPI keep_changing(void* unused) {
    static const uint64_t values[] = { 0, UINT64_MAX, 0x100000001, 0x0101010101010101, 0x10000000, 0x7fffffff7fffffff };

    for (unsigned n = 0; !over; n++) {
        for (int i = 0; i < THREADS; i++) {
            volatile uint64_t* p = (volatile uint64_t*)workers[i].changing;

            for (int j = 0; j < 64; j++)
                p[j] = values[n % ARRAYSIZE(values)];
        }
    }

    return 0;
}

static void check_stuck(HANDLE* threads) {
    bool stuck = false;

    for (int i = 0; i < THREADS; i++) {
        if (WaitForSingleObject(threads[i], 0) != WAIT_TIMEOUT ||
            (LONG64)GetTickCount64() - workers[i].since <= PATIENCE * 1000)
            continue;

        printf("STUCK %s\n", workers[i].now);

        stuck = true;
    }

    if (stuck)
        Sleep(INFINITE); // the test looks at what it's doing
}

static void print_results(void) {
    LONG all = 0, fine = 0;

    for (int i = 0; i < THREADS; i++) {
        all += workers[i].done;
        fine += workers[i].fine;

        if (workers[i].longest >= 1000)
            printf("%lld ms: %s\n", workers[i].longest, workers[i].slowest);
    }

    printf("%ld requests, of which %ld succeeded\n", all, fine);
    printf("ANYREQ_DONE\n");
}

int wmain(int argc, wchar_t** argv) {
    HANDLE threads[THREADS];
    ULONGLONG end;

    if (argc == 3 && !wcscmp(argv[1], L"remove"))
        return !remove_folder(argv[2]);

    if (argc == 3 && !wcscmp(argv[1], L"colon"))
        return !make_unopenable(argv[2]);

    if (argc < 4) {
        printf("usage: see anyreq/main.c\n");

        return 2;
    }

    setvbuf(stdout, NULL, _IONBF, 0);

    dir = argv[1];
    devices = argv + 4;
    device_count = argc - 4;
    end = GetTickCount64() + 1000 * _wcstoui64(argv[3], NULL, 10);

    for (int i = 0; i < THREADS; i++)
        init_worker(&workers[i], i, _wcstoui64(argv[2], NULL, 10));

    for (int i = 0; i < THREADS; i++)
        threads[i] = CreateThread(NULL, 0, run_worker, &workers[i], 0, NULL);

    CreateThread(NULL, 0, take_away, NULL, 0, NULL);
    CreateThread(NULL, 0, keep_changing, NULL, 0, NULL);

    while (GetTickCount64() < end) {
        Sleep(500);
        check_stuck(threads);
    }

    InterlockedExchange(&over, 1);

    while (WaitForMultipleObjects(THREADS, threads, TRUE, 500) == WAIT_TIMEOUT)
        check_stuck(threads);

    print_results();
    TerminateProcess(GetCurrentProcess(), 0); // don't do any cleanup

    return 0;
}
