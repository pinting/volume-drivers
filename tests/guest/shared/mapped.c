// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Mapped files that get deleted or replaced.

#include "shared.h"

#define SIZE (32u << 20)
#define OTHERS 6u

typedef enum { DELETE_IT, REPLACE_IT, DELETE_WITH_HANDLE, STEP_COUNT } step;

static const char* const step_names[] = { "delete", "replace", "delete, handle open" };

static const wchar_t* dir;
static uint32_t *want, *got;

static void make_pattern(uint32_t* p, uint32_t seed) {
    uint64_t x = mix(seed) + 1;

    for (uint32_t i = 0; i < SIZE / 4; i++)
        p[i] = next_random(&x);
}

static void write_file(const wchar_t* path, uint32_t seed) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("creating a file");

    make_pattern(want, seed);
    write_exactly(h, 0, want, SIZE, "writing a file");

    if (!FlushFileBuffers(h))
        die("flushing a file");

    CloseHandle(h);
}

// Changes that are made using the view, in addition to the file's pattern.
static void change(uint32_t* p) {
    for (uint32_t i = 0; i < SIZE / 4; i += 8192)
        p[i] = 0xabcd0000 + i / 8192;
}

// Maps a file and closes its handles, except that h is returned if it isn't NULL.
static uint32_t* map_file(const wchar_t* path, HANDLE* h) {
    HANDLE file = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);
    HANDLE mapping = file == INVALID_HANDLE_VALUE ? NULL : CreateFileMappingW(file, NULL, PAGE_READWRITE, 0, 0, NULL);
    uint32_t* view = mapping ? MapViewOfFile(mapping, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view)
        die("mapping a file");

    CloseHandle(mapping);

    if (h)
        *h = file;
    else
        CloseHandle(file);

    return view;
}

static uint32_t get_other_seed(step s, uint32_t i) {
    return 100 + 10 * s + i;
}

static void get_other_path(wchar_t* path, uint32_t i) {
    swprintf(path, MAX_PATH, L"%ls\\other%u", dir, i);
}

// Writes the files that take up the free space.
static void write_others(step s) {
    wchar_t path[MAX_PATH];

    for (uint32_t i = 0; i < OTHERS; i++) {
        get_other_path(path, i);
        write_file(path, get_other_seed(s, i));
    }
}

// Counts the pages of the view that don't have the file's contents.
static uint32_t count_bad_pages(uint32_t* view, uint32_t seed) {
    uint32_t bad = 0;

    // This writes the pages and removes them from our working set. Anything that's no longer cached
    // gets read again.
    FlushViewOfFile(view, 0);
    SetProcessWorkingSetSize(GetCurrentProcess(), (SIZE_T)-1, (SIZE_T)-1);
    make_pattern(want, seed);
    change(want);

    for (uint32_t i = 0; i < SIZE / 4; i += 1024)
        bad += memcmp(view + i, want + i, 4096) != 0;

    return bad;
}

// Counts the other files that have been damaged, and deletes all of them.
static uint32_t count_spoilt(step s) {
    wchar_t path[MAX_PATH];
    uint32_t spoilt = 0;

    for (uint32_t i = 0; i < OTHERS; i++) {
        HANDLE h;

        get_other_path(path, i);

        h = CreateFileW(path, GENERIC_READ, 0, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

        if (h == INVALID_HANDLE_VALUE)
            die("opening another file");

        make_pattern(want, get_other_seed(s, i));
        read_exactly(h, 0, got, SIZE, "reading another file");

        spoilt += memcmp(got, want, SIZE) != 0;

        CloseHandle(h);
        DeleteFileW(path);
    }

    return spoilt;
}

static void do_step(step s) {
    wchar_t path[MAX_PATH], new_path[MAX_PATH];
    uint32_t bad, spoilt;
    HANDLE h = NULL;
    uint32_t* view;
    DWORD error = 0;

    swprintf(path, MAX_PATH, L"%ls\\mapped%u", dir, s);
    swprintf(new_path, MAX_PATH, L"%ls\\new%u", dir, s);
    write_file(path, s);

    if (s == REPLACE_IT)
        write_file(new_path, 50);

    view = map_file(path, s == DELETE_WITH_HANDLE ? &h : NULL);

    change(view);

    if (!(s == REPLACE_IT ? MoveFileExW(new_path, path, MOVEFILE_REPLACE_EXISTING) : DeleteFileW(path)))
        error = GetLastError();

    write_others(s);

    bad = count_bad_pages(view, s);

    UnmapViewOfFile(view);

    if (h)
        CloseHandle(h);

    spoilt = count_spoilt(s);

    if (s == REPLACE_IT)
        DeleteFileW(path);

    // exFAT doesn't allow this while the file is mapped, so delete it now to free its space
    if (error && !DeleteFileW(s == REPLACE_IT ? new_path : path))
        die("deleting a file that isn't mapped any more");

    printf("%s: error %lu, %u of %u pages of the view wrong, %u other files wrong\n", step_names[s], error, bad,
           SIZE / 4096, spoilt);
}

int run_mapped(int argc, wchar_t** argv) {
    dir = argv[0];
    want = VirtualAlloc(NULL, SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    got = VirtualAlloc(NULL, SIZE, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

    if (!want || !got)
        die("allocating memory");

    for (int s = 0; s < STEP_COUNT; s++)
        do_step((step)s);

    printf("MAPPED_DONE\n");

    return 0;
}
