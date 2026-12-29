// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Several writers appending to the same file.

#include "fsx.h"

#define MAGIC 0x4c4f4741u
#define THREADS 64
#define RECORD_MAX 4096

typedef struct {
    uint32_t magic, thread, number;
    uint32_t size; // including this header
} record;

typedef struct {
    const wchar_t* path;
    uint32_t thread, records;
    DWORD flags;
    DWORD error;
} job;

static uint32_t choose_size(uint32_t thread, uint32_t number, DWORD flags) {
    return flags & FILE_FLAG_NO_BUFFERING ? RECORD_MAX : sizeof(record) + (thread * 131 + number * 37) % 900;
}

static uint8_t choose_filling(const record* r) {
    return (uint8_t)(r->thread * 7 + r->number);
}

// Cached writers use a handle that can only append. Unbuffered ones pass "at the end" as the
// offset, as Windows doesn't allow the former for unbuffered handles, including on NTFS.
static DWORD WINAPI run_writer(void* p) {
    job* j = p;
    bool unbuffered = (j->flags & FILE_FLAG_NO_BUFFERING) != 0;
    uint8_t* buf = VirtualAlloc(NULL, RECORD_MAX, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    HANDLE h = CreateFileW(j->path, unbuffered ? GENERIC_WRITE : FILE_APPEND_DATA | SYNCHRONIZE,
                           FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, j->flags, NULL);

    if (h == INVALID_HANDLE_VALUE) {
        j->error = GetLastError();

        return 1;
    }

    for (uint32_t i = 0; i < j->records && !j->error; i++) {
        record* r = (record*)buf;
        OVERLAPPED end = { .Offset = 0xffffffff, .OffsetHigh = 0xffffffff };
        DWORD done = 0;

        *r = (record){ .magic = MAGIC, .thread = j->thread, .number = i, .size = choose_size(j->thread, i, j->flags) };

        memset(buf + sizeof(*r), choose_filling(r), r->size - sizeof(*r));

        if (!WriteFile(h, buf, r->size, &done, unbuffered ? &end : NULL))
            j->error = GetLastError();
        else if (done != r->size)
            j->error = ERROR_WRITE_FAULT;
    }

    CloseHandle(h);

    return 0;
}

static void write_records(const wchar_t* path, uint32_t threads, uint32_t records, DWORD flags) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL), handles[THREADS];
    job jobs[THREADS];

    if (h == INVALID_HANDLE_VALUE)
        die("creating the file");

    CloseHandle(h);

    for (uint32_t i = 0; i < threads; i++) {
        jobs[i] = (job){ .path = path, .thread = i, .records = records, .flags = flags };
        handles[i] = CreateThread(NULL, 0, run_writer, &jobs[i], 0, NULL);
    }

    WaitForMultipleObjects(threads, handles, TRUE, INFINITE);

    for (uint32_t i = 0; i < threads; i++) {
        if (jobs[i].error) {
            printf("FAIL thread %u: error %lu\n", i, jobs[i].error);
            exit(1);
        }
    }
}

static bool is_whole(const record* r, uint64_t room, DWORD flags) {
    const uint8_t* data = (const uint8_t*)r;

    if (r->magic != MAGIC || r->size != choose_size(r->thread, r->number, flags) || r->size > room)
        return false;

    for (uint32_t i = sizeof(*r); i < r->size; i++)
        if (data[i] != choose_filling(r))
            return false;

    return true;
}

// Checks that all records are complete, and that those of each thread are in order.
static bool check_records(const uint8_t* data, uint64_t size, uint32_t threads, DWORD flags) {
    uint32_t next[THREADS] = { 0 };

    for (uint64_t at = 0; at + sizeof(record) <= size;) {
        const record* r = (const record*)(data + at);

        if (r->thread >= threads || r->number != next[r->thread] || !is_whole(r, size - at, flags)) {
            printf("FAIL at %llu: magic %08x thread %u seq %u len %u\n", (unsigned long long)at, r->magic, r->thread,
                   r->number, r->size);

            return false;
        }

        next[r->thread]++;
        at += r->size;
    }

    return true;
}

int run_append(int argc, wchar_t** argv) {
    uint32_t threads = wcstoul(argv[1], NULL, 10), records = wcstoul(argv[2], NULL, 10);
    uint64_t want = 0, size;
    DWORD flags = 0;
    uint8_t* data;
    HANDLE h;

    if (!threads || threads > THREADS)
        return 2;

    if (!wcscmp(argv[3], L"direct"))
        flags = FILE_FLAG_NO_BUFFERING;
    else if (!wcscmp(argv[3], L"through"))
        flags = FILE_FLAG_WRITE_THROUGH;

    write_records(argv[0], threads, records, flags);

    for (uint32_t i = 0; i < threads; i++)
        for (uint32_t k = 0; k < records; k++)
            want += choose_size(i, k, flags);

    h = CreateFileW(argv[0], GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("opening the file again");

    size = get_size(h);
    data = malloc(size + 1);

    if (!data || read_at(h, 0, data, size, "reading") != size)
        die("reading");

    CloseHandle(h);

    if (!check_records(data, size, threads, flags))
        return 1;

    if (size != want) {
        printf("FAIL the file has %llu bytes, %llu were appended\n", (unsigned long long)size,
               (unsigned long long)want);

        return 1;
    }

    printf("APPEND_OK %u records\n", threads * records);

    return 0;
}
