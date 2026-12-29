// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Uses small files while a large one is being written to a slow disk.

#include "shared.h"

#define MIB (1u << 20)
#define NUMBERS 1000 // per small file
#define KEPT 100u // number of small files that don't get deleted

enum { CREATE, REWRITE, RENAME, LIST, REMOVE, FLUSH, ACTION_COUNT };

static const char* const action_names[ACTION_COUNT] = { "create", "rewrite", "rename", "list", "delete", "flush" };

typedef struct {
    double worst, sum;
    uint32_t count;
} timing;

static timing timings[ACTION_COUNT];
static volatile LONG big_done;
static const wchar_t* dir;

static double get_seconds(void) {
    LARGE_INTEGER count, frequency;

    QueryPerformanceCounter(&count);
    QueryPerformanceFrequency(&frequency);

    return (double)count.QuadPart / (double)frequency.QuadPart;
}

// Records the time of an action that started at since, and returns the current time.
static double count_time(int action, double since) {
    timing* t = &timings[action];
    double now = get_seconds();

    t->worst = max(t->worst, now - since);
    t->sum += now - since;
    t->count++;

    return now;
}

static void make_path(wchar_t* path, const wchar_t* name, uint32_t number) {
    swprintf(path, MAX_PATH, L"%ls\\%ls%u", dir, name, number);
}

static void write_small(const wchar_t* path, uint32_t version, DWORD disposition, bool flush) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, disposition, 0, NULL);
    uint32_t numbers[NUMBERS];

    if (h == INVALID_HANDLE_VALUE)
        die("creating a small file");

    for (uint32_t i = 0; i < NUMBERS; i++)
        numbers[i] = version + i;

    write_exactly(h, 0, numbers, sizeof(numbers), "writing a small file");

    if (flush && !FlushFileBuffers(h))
        die("flushing a small file");

    CloseHandle(h);
}

static void check_small(const wchar_t* path, uint32_t version) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    uint32_t numbers[NUMBERS];

    if (h == INVALID_HANDLE_VALUE)
        die("opening a small file");

    read_exactly(h, 0, numbers, sizeof(numbers), "reading a small file");
    CloseHandle(h);

    for (uint32_t i = 0; i < NUMBERS; i++) {
        if (numbers[i] != version + i) {
            printf("FAIL %ls isn't what was written\n", path);
            exit(1);
        }
    }
}

static void list_folder(void) {
    wchar_t pattern[MAX_PATH];
    WIN32_FIND_DATAW entry;
    HANDLE h;

    swprintf(pattern, MAX_PATH, L"%ls\\*", dir);

    h = FindFirstFileW(pattern, &entry);

    if (h == INVALID_HANDLE_VALUE)
        die("listing the folder");

    while (FindNextFileW(h, &entry)) {
    }

    FindClose(h);
}

// Does each action once and measures the time.
static void use_small_file(uint32_t i) {
    wchar_t new_path[MAX_PATH], path[MAX_PATH];
    double now = get_seconds();

    make_path(new_path, L"new", i);
    make_path(path, L"small", i);
    write_small(new_path, i, CREATE_NEW, false);

    now = count_time(CREATE, now);

    write_small(new_path, i * 7, CREATE_ALWAYS, false);

    now = count_time(REWRITE, now);

    if (!MoveFileW(new_path, path))
        die("renaming a small file");

    now = count_time(RENAME, now);

    list_folder();

    now = count_time(LIST, now);

    if (i >= KEPT) {
        make_path(path, L"small", i - KEPT);
        check_small(path, (i - KEPT) * 7);

        if (!DeleteFileW(path))
            die("deleting a small file");

        now = count_time(REMOVE, now);
    }

    if (i % 20 == 19) {
        make_path(path, L"saved", 0);
        write_small(path, i, CREATE_ALWAYS, true);
        count_time(FLUSH, now);
    }
}

// The exit code is the number of files.
static DWORD WINAPI use_small_files(void* unused) {
    uint32_t i;

    for (i = 0; !big_done; i++) {
        use_small_file(i);
        Sleep(50);
    }

    return i;
}

static void fill(uint64_t* buf, uint32_t number) {
    for (uint32_t i = 0; i < MIB / 8; i++)
        buf[i] = mix((uint64_t)number << 17 | i);
}

static void write_big(const wchar_t* path, uint32_t mib, uint64_t* buf) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_ALWAYS, FILE_FLAG_SEQUENTIAL_SCAN, NULL);
    double start = get_seconds(), written;

    if (h == INVALID_HANDLE_VALUE)
        die("creating the big file");

    for (uint32_t i = 0; i < mib; i++) {
        fill(buf, i);
        write_exactly(h, (uint64_t)i * MIB, buf, MIB, "writing the big file");
    }

    written = get_seconds() - start;

    if (!FlushFileBuffers(h))
        die("flushing the big file");

    printf("the big file: written in %.1f s, on the disk after %.1f s\n", written, get_seconds() - start);
    CloseHandle(h);
}

static void check_big(const wchar_t* path, uint32_t mib, uint64_t* buf, uint64_t* want) {
    HANDLE h = CreateFileW(path, GENERIC_READ, 0, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("opening the big file");

    for (uint32_t i = 0; i < mib; i++) {
        fill(want, i);
        read_exactly(h, (uint64_t)i * MIB, buf, MIB, "reading the big file");

        if (memcmp(buf, want, MIB)) {
            printf("FAIL the big file at %u MiB isn't what was written\n", i);
            exit(1);
        }
    }

    CloseHandle(h);
}

int run_slow(int argc, wchar_t** argv) {
    uint32_t mib = wcstoul(argv[1], NULL, 10);
    uint64_t* buf = VirtualAlloc(NULL, 2 * MIB, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    wchar_t big[MAX_PATH], path[MAX_PATH];
    HANDLE thread;
    DWORD count;

    dir = argv[0];

    swprintf(big, MAX_PATH, L"%ls\\big", dir);

    thread = CreateThread(NULL, 0, use_small_files, NULL, 0, NULL);

    if (!buf || !thread)
        die("starting");

    write_big(big, mib, buf);
    InterlockedExchange(&big_done, 1);

    if (WaitForSingleObject(thread, 300000) || !GetExitCodeThread(thread, &count))
        die("waiting for the small files");

    for (uint32_t i = count > KEPT ? count - KEPT : 0; i < count; i++) {
        make_path(path, L"small", i);
        check_small(path, i * 7);
    }

    check_big(big, mib, buf, buf + MIB / 8);

    for (int i = 0; i < ACTION_COUNT; i++) {
        const timing* t = &timings[i];

        printf("%s: %u, %.3f s each, %.3f s the longest\n", action_names[i], t->count, t->sum / max(t->count, 1),
               t->worst);
    }

    printf("SLOW_OK\n");

    return 0;
}
