// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Writers on a volume that gets full, for test F38.
//
//   full <directory> <rounds> <seed>
//
// In each round, threads write files of all sizes (cached, unbuffered, preallocated, through a mapped view) until
// the disk is full. What a call has accepted has to be stored: a flush may not fail afterwards, and every file
// reads back what was written. The only error allowed is "disk full", and only where data is added. At "disk full",
// files can still be renamed, cut short and deleted, and the space of deleted files can be used again.
//
// One more file gets its space before all that; at "disk full", pages here and there in it are written: it has the
// space for them, but the file system may need some of its own (extents are split).
//
// Prints a line for each round, how many of those pages were written and refused, and FULL_OK or what went wrong.

#include "full.h"

#define THREADS 6

const wchar_t* directory;
volatile LONG failed;

static uint64_t seed;
static writer writers[THREADS];

void fail(const char* format, ...) {
    char text[600];
    va_list arguments;

    va_start(arguments, format);
    vsnprintf(text, sizeof(text), format, arguments);
    va_end(arguments);

    if (InterlockedIncrement(&failed) <= 8)
        printf("FULL_BAD %s\n", text);
}

bool is_disk_full(DWORD error) {
    return error == ERROR_DISK_FULL || error == ERROR_HANDLE_DISK_FULL;
}

uint64_t round_up(uint64_t size) {
    return (size + ALIGN - 1) & ~(uint64_t)(ALIGN - 1);
}

void make_content(uint8_t* p, uint64_t id, uint64_t offset, size_t size) {
    while (size) {
        uint64_t x = (offset / 8 + 1) * 0x9E3779B97F4A7C15ull ^ (id + seed) * 0xC2B2AE3D27D4EB4Full;
        size_t at = offset % 8, n = min(8 - at, size);

        x ^= x >> 29;
        x *= 0xBF58476D1CE4E5B9ull;
        x ^= x >> 32;

        memcpy(p, (uint8_t*)&x + at, n);

        p += n;
        offset += n;
        size -= n;
    }
}

static uint64_t get_free_space(void) {
    ULARGE_INTEGER size;

    return GetDiskFreeSpaceExW(directory, &size, NULL, NULL) ? size.QuadPart : 0;
}

static void run_writers(LPTHREAD_START_ROUTINE run) {
    HANDLE threads[THREADS];

    if (failed)
        return;

    for (int i = 0; i < THREADS; i++)
        threads[i] = CreateThread(NULL, 0, run, &writers[i], 0, NULL);

    WaitForMultipleObjects(THREADS, threads, TRUE, INFINITE);

    for (int i = 0; i < THREADS; i++)
        CloseHandle(threads[i]);
}

// The writers give up with some blocks left, or give back some: these go to a file as well, which goes with its handle.
static HANDLE take_last_blocks(uint8_t* buf) {
    wchar_t path[MAX_PATH];
    int refused = 0;
    HANDLE h;

    swprintf(path, MAX_PATH, L"%ls\\last", directory);

    h = CreateFileW(path, GENERIC_WRITE | DELETE, 0, NULL, CREATE_NEW, FILE_FLAG_DELETE_ON_CLOSE, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return NULL; // (not even that)

    memset(buf, 0x77, ALIGN);

    while (refused < 20) {
        DWORD done;

        if (WriteFile(h, buf, refused < 10 ? ALIGN : 1024, &done, NULL) && done)
            continue;

        if (!is_disk_full(GetLastError())) {
            fail("writing into the last blocks: error %lu", GetLastError());

            break;
        }

        refused++;
    }

    if (!FlushFileBuffers(h))
        fail("flushing the last blocks: error %lu", GetLastError());

    return h;
}

// Freed space can be used at once: by a file of half of it.
static void use_again(uint8_t* buf, uint64_t bytes) {
    wchar_t path[MAX_PATH];
    HANDLE h;

    swprintf(path, MAX_PATH, L"%ls\\again", directory);

    h = CreateFileW(path, GENERIC_WRITE | DELETE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_DELETE_ON_CLOSE, NULL);

    if (h == INVALID_HANDLE_VALUE) {
        fail("creating a file with %llu MB free: error %lu", 2 * MIB(bytes), GetLastError());

        return;
    }

    memset(buf, 0x5A, BUFFER);

    for (uint64_t offset = 0; offset < bytes; offset += BUFFER) {
        DWORD done;

        if (WriteFile(h, buf, BUFFER, &done, NULL) && done == BUFFER)
            continue;

        fail("writing with %llu MB free: error %lu after %llu MB", 2 * MIB(bytes), GetLastError(), MIB(offset));

        break;
    }

    if (!FlushFileBuffers(h))
        fail("flushing with %llu MB free: error %lu", 2 * MIB(bytes), GetLastError());

    CloseHandle(h);
}

// What a round did: free space, and what the files have, in bytes.
typedef struct {
    uint64_t before, full, freed;
    uint64_t written, kept;
    int files;
} totals;

static void check_totals(const totals* t, uint64_t empty) {
    if (failed)
        return;

    if (t->written < t->before / 2)
        fail("full after %llu MB, with %llu MB free before", MIB(t->written), MIB(t->before));

    if (t->freed <= t->full)
        fail("deleting half of the files freed nothing");

    // Some is for the metadata. What was overwritten or deleted just now is free after the next commit.
    uint64_t allowed = t->kept + t->kept / 16 + (16 << 20), taken = empty - t->freed;

    for (int i = 0; i < 30 && taken > allowed; i++) {
        Sleep(1000);
        taken = empty - get_free_space();
    }

    if (taken > allowed)
        fail("%llu MB are taken by files of %llu MB", MIB(taken), MIB(t->kept));
}

static void do_round(int round, int rounds, uint64_t empty) {
    totals t = { .before = get_free_space() };
    HANDLE last = NULL;

    run_writers(fill_disk);

    t.full = get_free_space();

    for (int i = 0; i < THREADS; i++) {
        t.written += writers[i].written;
        t.files += writers[i].count;
    }

    if (!failed)
        last = take_last_blocks(writers[0].buf);

    if (!failed)
        write_own(writers[0].buf, round, rounds);

    if (last)
        CloseHandle(last);

    run_writers(check_and_delete);

    t.freed = get_free_space();

    for (int i = 0; i < THREADS; i++)
        for (int k = 0; k < writers[i].count; k++)
            t.kept += round_up(writers[i].files[k].size);

    printf("round %d: %llu MB free, %llu MB written, %d files at \"disk full\" with %llu MB free, "
           "%llu MB after deleting half, with %llu MB in files\n",
           round + 1, MIB(t.before), MIB(t.written), t.files, MIB(t.full), MIB(t.freed), MIB(t.kept));

    check_totals(&t, empty);

    if (!failed)
        use_again(writers[0].buf, t.freed / 2);
}

int wmain(int argc, wchar_t** argv) {
    uint64_t empty;
    int rounds;

    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc != 4) {
        printf("usage: full <directory> <rounds> <seed>\n");

        return 2;
    }

    directory = argv[1];
    rounds = _wtoi(argv[2]);
    seed = _wcstoui64(argv[3], NULL, 10);

    CreateDirectoryW(directory, NULL);

    for (int i = 0; i < THREADS; i++)
        init_writer(&writers[i], i, seed);

    create_own();

    empty = get_free_space();

    for (int i = 0; i < rounds && !failed; i++)
        do_round(i, rounds, empty);

    run_writers(check_files); // what's left is still right
    check_own(writers[0].buf, writers[0].back);

    if (failed)
        return 1;

    printf("FULL_OK\n");

    return 0;
}
