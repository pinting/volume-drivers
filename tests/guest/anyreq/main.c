// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Requests as no sensible program would make them, for test F45: any program may, and Windows has to survive it.
//
//   anyreq <directory> <seed> <seconds> [\Device\Name of a control device]...
//   anyreq colon <directory>    makes a subvolume in it that Windows can't open by its name
//   anyreq remove <directory>   deletes it, with what is in it, also such names
//
// Threads open files, streams and folders in the directory, its volume and the control devices, and send them random
// requests: control codes, information of every class, EAs, security, listings, locks, reads, writes. Their buffers are
// good ones, none at all, too short, not writable, the kernel's, or taken away by another thread in the middle of the
// request; what is in them is random, too.
//
// Prints "STUCK <request>" for one that doesn't end, although it was cancelled, how long each thread's slowest one took
// and ANYREQ_DONE in the end.

#include "anyreq.h"

#define PATIENCE 20 // seconds without a request ending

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

// Deletes a file that nobody may open any more, by our own doing: makes room for a new one.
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
        Sleep(INFINITE); // the test looks at what it does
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

    while (GetTickCount64() < end) {
        Sleep(500);
        check_stuck(threads);
    }

    InterlockedExchange(&over, 1);

    while (WaitForMultipleObjects(THREADS, threads, TRUE, 500) == WAIT_TIMEOUT)
        check_stuck(threads);

    print_results();
    TerminateProcess(GetCurrentProcess(), 0); // (nothing is to be cleaned up)

    return 0;
}
