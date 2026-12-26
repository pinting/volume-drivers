// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Commits, many of them, also when there is hardly any room (test B32).

#include "btrtest.h"

#define FILES 60
#define LARGEST (1u << 20)
#define FILLER (8u << 20)
#define MAX_FILLERS 2000

typedef struct {
    const wchar_t* letter;
    uint64_t random;
    uint8_t *data, *got;
    uint64_t seeds[FILES]; // of the contents, 0: there is no such file
    uint32_t sizes[FILES];
    uint32_t filler_sizes[MAX_FILLERS];
    unsigned long fillers, written, full;
} near_full;

static void name_file(const near_full* t, wchar_t* path, const wchar_t* kind, unsigned long i) {
    swprintf(path, MAX_PATH, L"%lc:\\%ls%04lu", t->letter[0], kind, i);
}

// Writes a file anew; false: the volume is full, and the file is gone.
static bool replace_file(near_full* t, const wchar_t* path, uint64_t seed, uint32_t size) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING | FILE_FLAG_WRITE_THROUGH,
                           NULL);
    DWORD error = ERROR_SUCCESS;

    if (h != INVALID_HANDLE_VALUE) {
        fill_blocks(t->data, size, seed, true);

        if (!write_at(h, 0, t->data, size))
            error = GetLastError();

        CloseHandle(h);
    } else
        error = GetLastError();

    if (error == ERROR_SUCCESS)
        return true;

    if (error != ERROR_DISK_FULL) {
        SetLastError(error);
        die("replacing a file");
    }

    DeleteFileW(path);

    return false;
}

// What an earlier run has left.
static void delete_files(const near_full* t) {
    wchar_t path[MAX_PATH];

    for (unsigned long i = 0; i < MAX_FILLERS; i++) {
        name_file(t, path, L"file", i);
        DeleteFileW(path);
        name_file(t, path, L"filler", i);
        DeleteFileW(path);
    }

    commit(t->letter);
}

// Leaves no room, not even for what the driver itself would write as data.
static void fill_volume(near_full* t) {
    wchar_t path[MAX_PATH];

    for (uint32_t size = FILLER; size >= SECTOR && t->fillers < MAX_FILLERS;) {
        name_file(t, path, L"filler", t->fillers);

        if (replace_file(t, path, t->fillers + 1, size)) {
            t->filler_sizes[t->fillers] = size;
            t->fillers++;
        } else
            size /= 2;
    }
}

static void drop_filler(near_full* t) {
    wchar_t path[MAX_PATH];

    if (!t->fillers)
        return;

    name_file(t, path, L"filler", --t->fillers);

    if (!DeleteFileW(path))
        die("deleting a file");
}

// Most of the time as much is written as becomes free: a chunk then has as much in use as before, elsewhere.
static void replace_one(near_full* t) {
    uint32_t i = draw_below(&t->random, FILES);
    uint32_t size = t->seeds[i] ? t->sizes[i] : (1 + draw_below(&t->random, LARGEST / SECTOR)) * SECTOR;
    uint64_t seed = draw(&t->random) | 1;
    wchar_t path[MAX_PATH];

    name_file(t, path, L"file", i);

    if (replace_file(t, path, seed, size)) {
        t->seeds[i] = seed;
        t->sizes[i] = size;
        t->written++;
    } else {
        t->seeds[i] = 0;
        t->full++;
    }
}

static void check_file(near_full* t, const wchar_t* path, uint64_t seed, uint32_t size) {
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);
    DWORD got;

    if (h == INVALID_HANDLE_VALUE)
        die("opening a file");

    fill_blocks(t->data, size, seed, true);

    if (!read_at(h, 0, t->got, size, &got) || got != size || memcmp(t->got, t->data, size)) {
        fprintf(stderr, "FAIL %ls isn't what was written: error %lu, %lu of %u bytes\n", path, GetLastError(), got, size);
        exit(2);
    }

    CloseHandle(h);
}

static void check_files(near_full* t) {
    wchar_t path[MAX_PATH];

    for (unsigned long i = 0; i < FILES; i++) {
        name_file(t, path, L"file", i);

        if (t->seeds[i])
            check_file(t, path, t->seeds[i], t->sizes[i]);
    }

    for (unsigned long i = 0; i < t->fillers; i++) {
        name_file(t, path, L"filler", i);
        check_file(t, path, i + 1, t->filler_sizes[i]);
    }
}

int run_nearfull(int argc, wchar_t** argv) {
    unsigned long rounds = wcstoul(argv[2], NULL, 10);
    near_full t = { .letter = argv[0], .random = wcstoull(argv[1], NULL, 10) | 1,
                    .data = VirtualAlloc(NULL, FILLER, MEM_COMMIT, PAGE_READWRITE),
                    .got = VirtualAlloc(NULL, FILLER, MEM_COMMIT, PAGE_READWRITE) };

    if (!t.data || !t.got)
        die("memory");

    delete_files(&t);

    for (unsigned long i = 0; i < rounds; i++) {
        uint32_t what = draw_below(&t.random, 16);

        if (what == 0)
            fill_volume(&t);
        else if (what < 4)
            drop_filler(&t);
        else
            replace_one(&t);

        commit(t.letter);
    }

    check_files(&t);

    // with some room again, the last commit can write what is free, also of the chunks that it didn't change
    for (int i = 0; i < 20; i++) {
        drop_filler(&t);
    }

    commit(t.letter);
    replace_one(&t);
    commit(t.letter);
    printf("NEARFULL written=%lu full=%lu fillers=%lu\nNEARFULL_OK\n", t.written, t.full, t.fillers);

    return 0;
}

int run_commits(int argc, wchar_t** argv) {
    unsigned long times = wcstoul(argv[1], NULL, 10);
    LONG before = 0, after;
    wchar_t path[MAX_PATH];

    swprintf(path, MAX_PATH, L"%lc:\\again", argv[0][0]);

    // (the first quarter fills the driver's caches)
    for (unsigned long i = 0; i < times; i++) {
        put_text(path, i % 2 ? "one" : "another");
        commit(argv[0]);

        if (i == times / 4)
            before = paged_pieces();
    }

    after = paged_pieces();
    printf("COMMITS allocations=%ld to %ld\n", before, after);

    if (after - before > (LONG)times / 2) {
        fprintf(stderr, "FAIL the driver keeps memory with each commit\n");

        return 2;
    }

    printf("COMMITS_OK\n");

    return 0;
}
