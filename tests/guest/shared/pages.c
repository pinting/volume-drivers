// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Pages written here and there, then flushed, as databases and virtual machines do.

#include "shared.h"

#define PAGE 4096u
#define PAGES 1200u // the most a file has
#define FILES 3u

// A database changes its first pages most, a few at a time; a virtual machine's disk is written all over. (WinBtrfs
// stopped writing after some thousands of commits of the first kind, in a file of about 300 pages.)
typedef struct {
    uint32_t pages, at_once;
    bool front;
} kind;

static const kind kinds[FILES] = { { 300, 12, true }, { PAGES, 64, false }, { 300, 12, true } };

typedef struct {
    uint32_t number;
    HANDLE h;
    uint32_t count;
    uint32_t versions[PAGES]; // 0: never written, so zeros
} file;

static file files[FILES];
static uint64_t random_state;
static uint32_t written, flushes;
static _Alignas(PAGE) uint64_t buf[PAGE / 8];

static uint32_t below(uint32_t n) {
    return next_random(&random_state) % n;
}

static void open_file(file* f, const wchar_t* dir, DWORD access, DWORD disposition, DWORD flags) {
    wchar_t path[MAX_PATH];

    swprintf(path, MAX_PATH, L"%ls\\pages%u.bin", dir, f->number);

    f->h = CreateFileW(path, access, FILE_SHARE_READ, NULL, disposition, flags, NULL);

    if (f->h == INVALID_HANDLE_VALUE)
        die("opening a file");
}

static void make_page(uint64_t* page, const file* f, uint32_t n) {
    uint32_t version = f->versions[n];

    for (uint32_t i = 0; i < PAGE / 8; i++)
        page[i] = version ? mix((uint64_t)version << 32 | n << 8 | f->number) + i : 0;
}

// Makes the file shorter, as after VACUUM.
static void shorten(file* f) {
    f->count = below(f->count);

    memset(&f->versions[f->count], 0, (PAGES - f->count) * sizeof(f->versions[0]));
    set_size(f->h, (uint64_t)f->count * PAGE);
}

static uint32_t choose_page(const file* f, const kind* k) {
    uint32_t range = min(f->count + 8, k->pages), n;

    if (f->count < k->pages / 2)
        return f->count;

    n = below(range);

    return k->front ? (uint32_t)((uint64_t)n * n / range * n / range) : n;
}

static void do_commit(file* f, const kind* k) {
    uint32_t some = 1 + below(k->at_once);

    if (f->count > k->pages / 2 && below(2000) == 0)
        shorten(f);

    for (uint32_t i = 0; i < some; i++) {
        uint32_t n = choose_page(f, k);

        f->versions[n] = ++written;
        f->count = max(f->count, n + 1);

        make_page(buf, f, n);
        write_exactly(f->h, (uint64_t)n * PAGE, buf, PAGE, "writing a page");
    }

    if (!FlushFileBuffers(f->h)) {
        printf("(file %u, after %u flushes)\n", f->number, flushes);
        die("flushing");
    }

    flushes++;
}

static void check_file(file* f) {
    static uint64_t want[PAGE / 8];
    LARGE_INTEGER size;

    if (!GetFileSizeEx(f->h, &size) || size.QuadPart != (LONGLONG)f->count * PAGE) {
        printf("FAIL file %u has not the %u pages it should\n", f->number, f->count);
        exit(1);
    }

    for (uint32_t n = 0; n < f->count; n++) {
        make_page(want, f, n);
        read_exactly(f->h, (uint64_t)n * PAGE, buf, PAGE, "reading a page");

        if (memcmp(buf, want, PAGE)) {
            printf("FAIL page %u of file %u isn't what was written\n", n, f->number);
            exit(1);
        }
    }
}

int run_pages(int argc, wchar_t** argv) {
    const wchar_t* dir = argv[0];
    ULONGLONG end = GetTickCount64() + wcstoul(argv[1], NULL, 10) * 1000ULL;

    random_state = _wcstoui64(argv[2], NULL, 10) * 2 + 1;

    for (uint32_t i = 0; i < FILES; i++) {
        files[i].number = i;

        open_file(&files[i], dir, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS, 0);
    }

    while (GetTickCount64() < end) {
        uint32_t i = flushes / 4000 % FILES;

        do_commit(&files[i], &kinds[i]);
    }

    for (uint32_t i = 0; i < FILES; i++) {
        CloseHandle(files[i].h);
        open_file(&files[i], dir, GENERIC_READ, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING);
        check_file(&files[i]);
        CloseHandle(files[i].h);
    }

    printf("PAGES_OK %u pages written, %u flushes\n", written, flushes);

    return 0;
}
