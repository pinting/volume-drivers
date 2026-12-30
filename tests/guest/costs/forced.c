// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Writes that programs force to the disk, in the ways that databases, editors and logs do this.

#include "costs.h"

#define BLOCK 4096u
#define EXISTING (64u * MIB) // size of the file that's overwritten

#define THREADS 8
#define SHARE (8u * MIB) // size of each thread's own file

static char existing[MAX_PATH], appended[MAX_PATH];
static const char* root;

static const char* name_new(int i) {
    static char path[MAX_PATH];

    snprintf(path, MAX_PATH, "%s\\new%d", root, i);

    return path;
}

// Writes size bytes to random places in the existing file.
static void overwrite(int count, DWORD size, DWORD flags, bool flush) {
    HANDLE h = open_file(existing, GENERIC_WRITE, OPEN_EXISTING, flags);
    char* buf = VirtualAlloc(NULL, MIB, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    memcpy(buf, data, MIB);

    for (int i = 0; i < count; i++) {
        buf[0] = (char)i;
        write_at(h, (uint64_t)(next_random() % (EXISTING / size)) * size, buf, size);

        if (flush)
            flush_file(h);
    }

    VirtualFree(buf, 0, MEM_RELEASE);
    CloseHandle(h);
}

typedef struct {
    int number;
    int count;
    bool own_file;
    volatile LONG* stop; // if set, continue until this is set to 1
} writer;

static const char* name_own(int i, char* path) {
    snprintf(path, MAX_PATH, "%s\\own%d", root, i);

    return path;
}

// Overwrites random blocks and forces each to the disk, as one of several threads.
static DWORD WINAPI write_forced(void* param) {
    writer* w = param;
    char path[MAX_PATH];
    HANDLE h = open_file(w->own_file ? name_own(w->number, path) : existing, GENERIC_WRITE, OPEN_EXISTING, 0);
    uint32_t blocks = (w->own_file ? SHARE : EXISTING) / BLOCK;
    uint32_t state = 0x9e3779b9u + (uint32_t)w->number * 7919 + GetTickCount();

    for (int i = 0; w->stop ? !*w->stop : i < w->count; i++) {
        state = state * 1664525u + 1013904223u;
        write_at(h, (uint64_t)((state >> 8) % blocks) * BLOCK, data + (state >> 13) % (MIB - BLOCK), BLOCK);
        flush_file(h);
    }

    CloseHandle(h);

    return 0;
}

// Several programs force writes at the same time, to files of their own or all to the same one.
static void write_together(int count, bool own_files) {
    HANDLE threads[THREADS];
    writer writers[THREADS];

    for (int i = 0; i < THREADS; i++) {
        writers[i] = (writer) { i, count / THREADS, own_files, NULL };
        threads[i] = CreateThread(NULL, 0, write_forced, &writers[i], 0, NULL);
    }

    WaitForMultipleObjects(THREADS, threads, TRUE, INFINITE);

    for (int i = 0; i < THREADS; i++)
        CloseHandle(threads[i]);
}

// Reads from one file or writes to it, past the cache, while another program forces writes to its own file.
// Returns how long that took in ms.
static double work_beside(int count, bool read) {
    HANDLE h = open_file(existing, GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);
    char* buf = VirtualAlloc(NULL, BLOCK, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    volatile LONG stop = 0;
    writer w = { 0, 0, true, &stop };
    HANDLE thread = CreateThread(NULL, 0, write_forced, &w, 0, NULL);
    double start;

    Sleep(100);
    start = get_ms();

    for (int i = 0; i < count; i++) {
        uint64_t offset = (uint64_t)(next_random() % (EXISTING / BLOCK)) * BLOCK;

        if (read) {
            OVERLAPPED at = { 0 };
            DWORD done;

            at.Offset = (DWORD)offset;

            if (!ReadFile(h, buf, BLOCK, &done, &at) || done != BLOCK)
                fail("reading");
        } else
            write_at(h, offset, buf, BLOCK);
    }

    start = get_ms() - start;
    InterlockedExchange(&stop, 1);
    WaitForSingleObject(thread, INFINITE);
    CloseHandle(thread);
    CloseHandle(h);
    VirtualFree(buf, 0, MEM_RELEASE);

    return start;
}

static void append(int count) {
    HANDLE h = open_file(appended, GENERIC_WRITE, OPEN_ALWAYS, 0);
    LARGE_INTEGER zero = { 0 };

    if (!SetFilePointerEx(h, zero, NULL, FILE_END))
        fail("seeking");

    for (int i = 0; i < count; i++) {
        write_all(h, data, BLOCK);
        flush_file(h);
    }

    CloseHandle(h);
}

static void create_new(int count) {
    for (int i = 0; i < count; i++)
        create_file(name_new(i), BLOCK, true);
}

// Saves a file like an editor does: writes a new one, and puts it in the old one's place.
static void replace(int count) {
    char target[MAX_PATH];

    snprintf(target, MAX_PATH, "%s\\saved", root);

    for (int i = 0; i < count; i++) {
        create_file(name_new(0), BLOCK, true);

        if (!MoveFileExA(name_new(0), target, MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH))
            fail("replacing");
    }
}

void prepare_forced(const char* dir) {
    HANDLE h;

    CreateDirectoryA(dir, NULL);
    snprintf(existing, MAX_PATH, "%s\\existing", dir);
    h = open_file(existing, GENERIC_WRITE, CREATE_ALWAYS, 0);

    for (uint32_t i = 0; i < EXISTING / MIB; i++)
        write_all(h, data, sizeof(data));

    flush_file(h);
    CloseHandle(h);
    root = dir;

    for (int i = 0; i < THREADS; i++) {
        char path[MAX_PATH];

        h = open_file(name_own(i, path), GENERIC_WRITE, CREATE_ALWAYS, 0);

        for (uint32_t j = 0; j < SHARE / MIB; j++)
            write_all(h, data, sizeof(data));

        flush_file(h);
        CloseHandle(h);
    }
}

void run_forced(const char* dir, int count, const char* kind) {
    double start, took = 0;

    root = dir;
    snprintf(existing, MAX_PATH, "%s\\existing", dir);
    snprintf(appended, MAX_PATH, "%s\\appended", dir);
    start = get_ms();

    if (!strcmp(kind, "flush_4k"))
        overwrite(count, BLOCK, 0, true);
    else if (!strcmp(kind, "through_4k"))
        overwrite(count, BLOCK, FILE_FLAG_WRITE_THROUGH, false);
    else if (!strcmp(kind, "uncached_4k"))
        overwrite(count, BLOCK, FILE_FLAG_WRITE_THROUGH | FILE_FLAG_NO_BUFFERING, false);
    else if (!strcmp(kind, "ring_4k"))
        overwrite_ring(existing, EXISTING / BLOCK, count, false, false);
    else if (!strcmp(kind, "ring_flush_4k"))
        overwrite_ring(existing, EXISTING / BLOCK, count, false, true);
    else if (!strcmp(kind, "ring_through_4k"))
        overwrite_ring(existing, EXISTING / BLOCK, count, true, false);
    else if (!strcmp(kind, "flush_64k"))
        overwrite(count, 16 * BLOCK, 0, true);
    else if (!strcmp(kind, "flush_1m"))
        overwrite(count, MIB, 0, true);
    else if (!strcmp(kind, "append_4k"))
        append(count);
    else if (!strcmp(kind, "create_4k"))
        create_new(count);
    else if (!strcmp(kind, "replace_4k"))
        replace(count);
    else if (!strcmp(kind, "own_files_4k"))
        write_together(count, true);
    else if (!strcmp(kind, "same_file_4k"))
        write_together(count, false);
    else if (!strcmp(kind, "read_beside"))
        took = work_beside(count, true);
    else if (!strcmp(kind, "write_beside"))
        took = work_beside(count, false);
    else {
        SetLastError(ERROR_INVALID_PARAMETER);
        fail(kind);
    }

    if (took == 0)
        took = get_ms() - start;

    printf("RESULT us=%.2f\n", took * 1000 / count);

    // not part of the measurement: the next round creates the same files again
    if (!strcmp(kind, "create_4k")) {
        for (int i = 0; i < count; i++)
            delete_file(name_new(i));
    }
}
