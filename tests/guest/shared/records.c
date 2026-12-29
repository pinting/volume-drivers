// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Records of several threads in the same file, using all types of handles.

#include "shared.h"

#define RECORD 700u // size of a cached record in bytes
#define RECORDS 12000u // 8.4 MB in total
#define VIEW (1u << 20) // size of the mapping, and initial size of the file
#define BLOCK 4096u
#define BLOCKS_START (16u << 20)
#define BLOCKS 2000u

typedef enum { CACHED, THROUGH, UNBUFFERED, MAPPED } way;

static const char* const way_names[] = { "cached", "write-through", "unbuffered", "mapped" };

typedef struct {
    uint32_t magic, kind, index, version;
} head;

// A record or a block.
typedef struct {
    bool is_block;
    uint32_t index, size;
    uint64_t offset;
    uint16_t* version; // last version written by its owner, or 0
} item;

typedef struct {
    const wchar_t* path;
    uint32_t id, threads;
    uint64_t random, operations;
    uint8_t* view;
    HANDLE handles[3]; // one for each way of writing
    char failure[300];
} worker;

static uint16_t record_versions[RECORDS], block_versions[BLOCKS]; // each only gets written by its owner
static volatile LONG stop;

static item get_item(bool is_block, uint32_t index) {
    if (is_block)
        return (item){ true, index, BLOCK, BLOCKS_START + (uint64_t)index * BLOCK, &block_versions[index] };

    return (item){ false, index, RECORD, (uint64_t)index * RECORD, &record_versions[index] };
}

static void make_content(uint8_t* buf, const item* i) {
    head h = { 0x53484152, i->is_block, i->index, *i->version };

    // never written, so it's either a hole or beyond the end
    if (!h.version) {
        memset(buf, 0, i->size);

        return;
    }

    memcpy(buf, &h, sizeof(h));

    for (uint32_t k = sizeof(h); k < i->size; k++)
        buf[k] = (uint8_t)(h.index * 31 + h.version * 17 + k);
}

static bool transfer(HANDLE h, bool write, const item* i, uint8_t* buf, DWORD* got) {
    OVERLAPPED o = { .Offset = (DWORD)i->offset, .OffsetHigh = (DWORD)(i->offset >> 32) };

    *got = 0;

    if (write)
        return WriteFile(h, buf, i->size, got, &o);

    return ReadFile(h, buf, i->size, got, &o) || GetLastError() == ERROR_HANDLE_EOF;
}

static bool read_item(worker* w, HANDLE h, const char* how, const item* i, uint8_t* buf) {
    DWORD got;

    if (!transfer(h, false, i, buf, &got)) {
        snprintf(w->failure, sizeof(w->failure), "reading (%s) at %llu: error %lu", how, (unsigned long long)i->offset,
                 GetLastError());

        return false;
    }

    if (got < i->size && *i->version) {
        snprintf(w->failure, sizeof(w->failure), "reading (%s) at %llu: %lu bytes of %u, the file ends too early", how,
                 (unsigned long long)i->offset, got, i->size);

        return false;
    }

    memset(buf + got, 0, i->size - got);

    return true;
}

// Compares the contents of an item with what its owner wrote last. If there's no handle, uses the
// view.
static bool check_item(worker* w, HANDLE h, const char* how, const item* i, uint8_t* buf) {
    const head* found = (const head*)buf;
    uint8_t want[BLOCK];
    uint32_t k = 0;

    make_content(want, i);

    if (!h)
        memcpy(buf, w->view + i->offset, i->size);
    else if (!read_item(w, h, how, i, buf))
        return false;

    while (k < i->size && buf[k] == want[k])
        k++;

    if (k == i->size)
        return true;

    snprintf(w->failure, sizeof(w->failure),
             "%s read of %s %u at %llu differs at +%u: %02x, not %02x (version %u; its head says %08x %u %u %u)", how,
             i->is_block ? "block" : "record", i->index, (unsigned long long)i->offset, k, buf[k], want[k], *i->version,
             found->magic, found->kind, found->index, found->version);

    return false;
}

static bool write_item(worker* w, way how, const item* i, uint8_t* buf) {
    DWORD done;

    ++*i->version;

    make_content(buf, i);

    if (how == MAPPED) {
        memcpy(w->view + i->offset, buf, i->size);

        return true;
    }

    if (transfer(w->handles[how], true, i, buf, &done) && done == i->size)
        return true;

    snprintf(w->failure, sizeof(w->failure), "writing (%s) at %llu: error %lu", way_names[how],
             (unsigned long long)i->offset, GetLastError());

    return false;
}

// Usually this writes one of the worker's own items and reads it back.
static bool do_operation(worker* w, uint8_t* buf) {
    uint32_t dice = next_random(&w->random) % 100;
    bool is_block = dice >= 85;
    // use higher ones later on, so that the file grows
    uint32_t limit = (uint32_t)min(is_block ? BLOCKS : RECORDS, 1600 + w->operations * w->threads / 16);
    uint32_t index = next_random(&w->random) % (limit / w->threads) * w->threads + w->id;
    item i = get_item(is_block, index);
    way writing = CACHED, reading = CACHED;

    if (is_block)
        writing = reading = UNBUFFERED;
    else {
        bool mappable = i.offset + i.size <= VIEW;

        if (dice < 5)
            writing = THROUGH;
        else if (dice < 30 && mappable)
            writing = MAPPED;

        if (dice % 3 == 0 && mappable)
            reading = MAPPED;
    }

    w->operations++;

    if (dice % 4 && !write_item(w, writing, &i, buf))
        return false;

    return check_item(w, reading == MAPPED ? NULL : w->handles[reading], way_names[reading], &i, buf);
}

static DWORD WINAPI run_worker(void* p) {
    static const DWORD flags[] = { 0, FILE_FLAG_WRITE_THROUGH, FILE_FLAG_NO_BUFFERING };
    worker* w = p;
    uint8_t* buf = VirtualAlloc(NULL, BLOCK, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    for (int i = 0; i < 3; i++) {
        w->handles[i] = CreateFileW(w->path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL,
                                    OPEN_EXISTING, flags[i], NULL);

        if (w->handles[i] == INVALID_HANDLE_VALUE)
            snprintf(w->failure, sizeof(w->failure), "opening: error %lu", GetLastError());
    }

    while (!stop && !w->failure[0])
        do_operation(w, buf);

    if (w->failure[0])
        InterlockedExchange(&stop, 1);

    for (int i = 0; i < 3; i++)
        CloseHandle(w->handles[i]);

    return 0;
}

// Runs the workers for this long, and returns the number of operations.
static uint64_t run_workers(const wchar_t* path, uint32_t threads, uint32_t seconds, uint64_t seed, uint8_t* view) {
    static worker workers[MAX_THREADS];
    HANDLE handles[MAX_THREADS];
    uint64_t operations = 0;
    bool failed = false;

    for (uint32_t i = 0; i < threads; i++) {
        workers[i] = (worker){
            .path = path,
            .id = i,
            .threads = threads,
            .random = mix(seed + 1) + i * 77 + 1,
            .view = view,
        };

        handles[i] = CreateThread(NULL, 0, run_worker, &workers[i], 0, NULL);
    }

    WaitForMultipleObjects(threads, handles, TRUE, seconds * 1000);
    InterlockedExchange(&stop, 1);
    WaitForMultipleObjects(threads, handles, TRUE, INFINITE);

    for (uint32_t i = 0; i < threads; i++) {
        operations += workers[i].operations;

        if (!workers[i].failure[0])
            continue;

        printf("FAIL thread %u: %s\n", i, workers[i].failure);

        failed = true;
    }

    if (failed)
        exit(1);

    return operations;
}

// Reads everything again using a new handle.
static void check_file(const wchar_t* path) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    worker w = { .path = path };
    uint8_t buf[BLOCK];

    if (h == INVALID_HANDLE_VALUE)
        die("opening the file again");

    for (uint32_t i = 0; i < RECORDS + BLOCKS; i++) {
        item it = i < RECORDS ? get_item(false, i) : get_item(true, i - RECORDS);

        if (!check_item(&w, h, "last", &it, buf)) {
            printf("FAIL %s\n", w.failure);
            exit(1);
        }
    }

    CloseHandle(h);
}

int run_records(int argc, wchar_t** argv) {
    uint32_t threads = wcstoul(argv[1], NULL, 10);
    uint64_t operations;
    uint8_t* view;
    HANDLE h, mapping;

    if (!threads || threads > MAX_THREADS)
        return 2;

    h = CreateFileW(argv[0], GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, CREATE_ALWAYS, 0,
                    NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("making the file");

    set_size(h, VIEW);

    mapping = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    view = mapping ? MapViewOfFile(mapping, FILE_MAP_WRITE | FILE_MAP_READ, 0, 0, VIEW) : NULL;

    if (!view)
        die("mapping the file");

    operations = run_workers(argv[0], threads, wcstoul(argv[2], NULL, 10), _wcstoui64(argv[3], NULL, 10), view);

    UnmapViewOfFile(view);
    CloseHandle(mapping);
    CloseHandle(h);
    check_file(argv[0]);
    printf("SHARED_OK %llu operations\n", (unsigned long long)operations);

    return 0;
}
