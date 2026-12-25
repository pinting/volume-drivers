/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Copyright (C) 2026 Dénes Tornyi */

/* Writers on a volume that gets full, for test F38.
 *
 *   full <directory> <rounds> <seed>
 *
 * In each round, threads write files of all sizes (cached, unbuffered, preallocated, through a mapped view) until
 * the disk is full. What a call has accepted has to be stored: a flush may not fail afterwards, and every file
 * reads back what was written. The only error allowed is "disk full", and only where data is added. At "disk full",
 * files can still be renamed, cut short and deleted, and the space of deleted files can be used again.
 *
 * One more file gets its space before all that; at "disk full", pages here and there in it are written: it has the
 * space for them, but the file system may need some of its own (extents are split).
 *
 * Prints a line for each round, how many of those pages were written and refused, and FULL_OK or what went wrong.
 */

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define THREADS 6
#define MAX_FILES 4000
#define BUF (1u << 20)
#define ALIGN 4096u

enum { CACHED, UNBUFFERED, PREALLOCATED, MAPPED, KINDS };
static const char* const kind_name[KINDS] = { "cached", "unbuffered", "preallocated", "mapped" };

typedef struct {
    uint64_t id, size;
    int kind;
    bool there;
} file;

typedef struct {
    int nr;
    uint64_t rng, written;
    file files[MAX_FILES];
    int count, full;
    uint8_t *buf, *back;
} writer;

static const wchar_t* dir;
static uint64_t seed;
static volatile LONG failed;

static void fail(const char* fmt, ...) {
    char text[600];
    va_list ap;

    va_start(ap, fmt);
    vsnprintf(text, sizeof(text), fmt, ap);
    va_end(ap);

    if (InterlockedIncrement(&failed) <= 8)
        printf("FULL_BAD %s\n", text);
}

static uint64_t rnd(writer* w) {
    w->rng ^= w->rng << 13;
    w->rng ^= w->rng >> 7;
    w->rng ^= w->rng << 17;

    return w->rng;
}

/* the byte at each offset follows from the file and the offset */
static void pattern(uint8_t* p, uint64_t id, uint64_t off, size_t len) {
    while (len) {
        uint64_t x = (off / 8 + 1) * 0x9E3779B97F4A7C15ull ^ (id + seed) * 0xC2B2AE3D27D4EB4Full;
        size_t at = off % 8, n = 8 - at < len ? 8 - at : len;

        x ^= x >> 29;
        x *= 0xBF58476D1CE4E5B9ull;
        x ^= x >> 32;

        memcpy(p, (uint8_t*)&x + at, n);

        p += n;
        off += n;
        len -= n;
    }
}

static wchar_t* path(const writer* w, uint64_t id, const wchar_t* ext) {
    static __thread wchar_t buf[2][MAX_PATH];
    static __thread int n;
    wchar_t* p = buf[n++ % 2];

    _snwprintf(p, MAX_PATH, L"%ls\\w%d\\%llu%ls", dir, w->nr, (unsigned long long)id, ext);

    return p;
}

static uint64_t pick_size(writer* w) {
    switch (rnd(w) % 5) {
    case 0: return rnd(w) % 900;            /* with the metadata, where the file system does that */
    case 1: return rnd(w) % 40000;
    case 2: return rnd(w) % (1 << 20);
    default: return rnd(w) % (12 << 20);
    }
}

/* Writes f; returns false once the disk is full. f->size is what was accepted. */
static bool write_file(writer* w, file* f) {
    uint64_t want = pick_size(w), off = 0;
    DWORD flags = f->kind == UNBUFFERED ? FILE_FLAG_NO_BUFFERING : 0, n, err = 0;
    HANDLE h, map = NULL;
    uint8_t* view = NULL;
    LARGE_INTEGER end;

    f->size = 0;
    f->there = false;

    if (f->kind == UNBUFFERED)
        want = (want + ALIGN - 1) & ~(uint64_t)(ALIGN - 1);

    h = CreateFileW(path(w, f->id, L""), GENERIC_READ | GENERIC_WRITE | DELETE, FILE_SHARE_READ, NULL, CREATE_NEW,
                    flags, NULL);

    if (h == INVALID_HANDLE_VALUE) {
        if (GetLastError() != ERROR_DISK_FULL)
            fail("creating a file: error %lu", GetLastError());

        return false;
    }

    f->there = true;

    if (f->kind == PREALLOCATED && want) {
        FILE_ALLOCATION_INFO a;

        a.AllocationSize.QuadPart = (LONGLONG)want;

        if (!SetFileInformationByHandle(h, FileAllocationInfo, &a, sizeof(a)))
            err = GetLastError();
    } else if (f->kind == MAPPED && want) {
        /* the file is made as long as the mapping: whoever does that has the space, or is told here */
        map = CreateFileMappingW(h, NULL, PAGE_READWRITE, (DWORD)(want >> 32), (DWORD)want, NULL);

        if (!map || !(view = MapViewOfFile(map, FILE_MAP_WRITE, 0, 0, 0)))
            err = GetLastError();
        else {
            pattern(view, f->id, 0, want);

            f->size = want;

            if (!FlushViewOfFile(view, 0))
                fail("flushing a mapped view of %llu bytes, which the file had been made long enough for: error %lu",
                     (unsigned long long)want, GetLastError());

            UnmapViewOfFile(view);
        }

        if (map)
            CloseHandle(map);
    }

    while (!err && f->kind != MAPPED && off < want) {
        DWORD len = (DWORD)(1 + rnd(w) % BUF);

        if (f->kind == UNBUFFERED)
            len = (len + ALIGN - 1) & ~(ALIGN - 1);

        if (len > want - off)
            len = (DWORD)(want - off);

        pattern(w->buf, f->id, off, len);

        n = 0;

        if (!WriteFile(h, w->buf, len, &n, NULL))
            err = GetLastError();
        else if (n != len) /* (as much as there was room for) */
            err = ERROR_DISK_FULL;

        off += n;
        f->size = off;
    }

    if (err && err != ERROR_DISK_FULL && err != ERROR_HANDLE_DISK_FULL)
        fail("writing a %s file at %llu: error %lu", kind_name[f->kind], (unsigned long long)off, err);

    if (err) { /* what a failed call may have left behind it */
        end.QuadPart = (LONGLONG)f->size;

        if (!SetFilePointerEx(h, end, NULL, FILE_BEGIN) || !SetEndOfFile(h))
            fail("cutting a %s file to the %llu bytes accepted: error %lu", kind_name[f->kind],
                 (unsigned long long)f->size, GetLastError());
    }

    if ((err || rnd(w) % 2) && !FlushFileBuffers(h))
        fail("flushing a %s file of %llu bytes, all accepted: error %lu", kind_name[f->kind],
             (unsigned long long)f->size, GetLastError());

    CloseHandle(h);

    w->written += f->size;

    return !err;
}

static void check_file(writer* w, const file* f) {
    HANDLE h = CreateFileW(path(w, f->id, L""), GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING,
                           FILE_FLAG_SEQUENTIAL_SCAN, NULL);

    uint64_t off = 0;
    LARGE_INTEGER size;
    DWORD n;

    if (h == INVALID_HANDLE_VALUE) {
        fail("opening a %s file: error %lu", kind_name[f->kind], GetLastError());

        return;
    }

    if (!GetFileSizeEx(h, &size) || (uint64_t)size.QuadPart != f->size)
        fail("a %s file has %lld bytes, not %llu", kind_name[f->kind], (long long)size.QuadPart,
             (unsigned long long)f->size);

    while (off < f->size) {
        if (!ReadFile(h, w->back, BUF, &n, NULL) || !n) {
            fail("reading a %s file at %llu of %llu: error %lu", kind_name[f->kind], (unsigned long long)off,
                 (unsigned long long)f->size, GetLastError());

            break;
        }

        pattern(w->buf, f->id, off, n);

        if (memcmp(w->buf, w->back, n)) {
            size_t i = 0;

            while (w->buf[i] == w->back[i])
                i++;

            fail("a %s file of %llu bytes reads back wrong from %llu on", kind_name[f->kind],
                 (unsigned long long)f->size, (unsigned long long)(off + i));

            break;
        }

        off += n;
    }

    CloseHandle(h);
}

static DWORD WINAPI fill(void* arg) {
    writer* w = arg;

    w->written = 0;

    for (w->full = 0; w->full < 3 && w->count < MAX_FILES && !failed;) {
        file* f = &w->files[w->count];

        f->id = (uint64_t)w->nr << 32 | (uint32_t)rnd(w);
        f->kind = (int)(rnd(w) % KINDS);

        if (!write_file(w, f))
            w->full++;

        if (f->there)
            w->count++;
    }

    return 0;
}

/* at "disk full" */
static DWORD WINAPI check_and_free(void* arg) {
    writer* w = arg;
    int i, kept = 0;

    for (i = 0; i < w->count && !failed; i++)
        check_file(w, &w->files[i]);

    for (i = 0; i < w->count && !failed; i++) {
        file* f = &w->files[i];

        if (rnd(w) % 4 == 0) { /* renamed there and back */
            wchar_t *a = path(w, f->id, L""), *b = path(w, f->id, L".new");

            if (!MoveFileExW(a, b, 0) || !MoveFileExW(b, a, 0))
                fail("renaming a file: error %lu", GetLastError());
        }

        if (rnd(w) % 2) {
            if (!DeleteFileW(path(w, f->id, L"")))
                fail("deleting a file: error %lu", GetLastError());
        } else
            w->files[kept++] = *f;
    }

    w->count = kept;

    return 0;
}

static uint64_t free_space(void) {
    ULARGE_INTEGER n;

    return GetDiskFreeSpaceExW(dir, &n, NULL, NULL) ? n.QuadPart : 0;
}

static void all(LPTHREAD_START_ROUTINE what, writer* w) {
    HANDLE t[THREADS];
    int i;

    for (i = 0; i < THREADS; i++)
        t[i] = CreateThread(NULL, 0, what, &w[i], 0, NULL);

    WaitForMultipleObjects(THREADS, t, TRUE, INFINITE);

    for (i = 0; i < THREADS; i++)
        CloseHandle(t[i]);
}

/* the freed space can be used at once: a file of half of it */
static void use_again(writer* w, uint64_t bytes) {
    HANDLE h = CreateFileW(path(w, 0, L".again"), GENERIC_WRITE | DELETE, 0, NULL, CREATE_ALWAYS,
                           FILE_FLAG_DELETE_ON_CLOSE, NULL);

    uint64_t off = 0;
    DWORD n;

    if (h == INVALID_HANDLE_VALUE) {
        fail("creating a file with %llu MB free: error %lu", (unsigned long long)(bytes >> 19), GetLastError());

        return;
    }

    memset(w->buf, 0x5A, BUF);

    for (; off < bytes; off += n)
        if (!WriteFile(h, w->buf, BUF, &n, NULL) || n != BUF) {
            fail("writing with %llu MB free: error %lu after %llu MB", (unsigned long long)(bytes >> 19),
                 GetLastError(), (unsigned long long)(off >> 20));

            break;
        }

    if (!FlushFileBuffers(h))
        fail("flushing with %llu MB free: error %lu", (unsigned long long)(bytes >> 19), GetLastError());

    CloseHandle(h);
}

/* ---- the file that has its space ---- */

#define OWN_PAGES 12288
#define OWN_ID 0xFFFFFFFFull

static uint8_t own_there[OWN_PAGES];
static int own_written, own_refused;

static HANDLE own_new(void) {
    HANDLE h;
    FILE_ALLOCATION_INFO a;
    LARGE_INTEGER end;
    wchar_t p[MAX_PATH];

    end.QuadPart = a.AllocationSize.QuadPart = (LONGLONG)OWN_PAGES * ALIGN;

    _snwprintf(p, MAX_PATH, L"%ls\\own", dir);

    h = CreateFileW(p, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ, NULL, CREATE_NEW, 0, NULL);

    if (h == INVALID_HANDLE_VALUE || !SetFileInformationByHandle(h, FileAllocationInfo, &a, sizeof(a)) ||
        !SetFilePointerEx(h, end, NULL, FILE_BEGIN) || !SetEndOfFile(h))
        fail("a file that has its space: error %lu", GetLastError());

    return h;
}

/* the writers give up with some blocks left, or give back some: these go to a file as well */
static void last_blocks(uint8_t* buf, int round) {
    wchar_t p[MAX_PATH];
    HANDLE h;
    DWORD n;
    int refused = 0;

    _snwprintf(p, MAX_PATH, L"%ls\\last%d", dir, round);

    h = CreateFileW(p, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return; /* (not even that) */

    memset(buf, 0x77, ALIGN);

    while (refused < 20) {
        if (WriteFile(h, buf, refused < 10 ? ALIGN : 1024, &n, NULL) && n)
            continue;

        if (GetLastError() != ERROR_DISK_FULL) {
            fail("writing into the last blocks: error %lu", GetLastError());

            break;
        }

        refused++;
    }

    if (!FlushFileBuffers(h))
        fail("flushing the last blocks: error %lu", GetLastError());

    CloseHandle(h);
}

static bool at(HANDLE h, int page) {
    LARGE_INTEGER to;

    to.QuadPart = (LONGLONG)page * ALIGN;

    return SetFilePointerEx(h, to, NULL, FILE_BEGIN);
}

/* one page in so many, others in each round */
static void own_write(HANDLE h, uint8_t* buf, int round, int rounds) {
    DWORD n;
    int i;

    for (i = 2 * round + 1; i < OWN_PAGES && !failed; i += 2 * rounds) {
        pattern(buf, OWN_ID, (uint64_t)i * ALIGN, ALIGN);

        if (at(h, i) && WriteFile(h, buf, ALIGN, &n, NULL) && n == ALIGN) {
            own_there[i] = 1;
            own_written++;
        } else if (GetLastError() == ERROR_DISK_FULL)
            own_refused++;
        else
            fail("writing into a file that has its space: error %lu", GetLastError());
    }

    if (!FlushFileBuffers(h))
        fail("flushing the file that has its space: error %lu", GetLastError());
}

static void own_check(HANDLE h, uint8_t* want, uint8_t* got) {
    DWORD n;
    int i;

    for (i = 0; i < OWN_PAGES && !failed; i++) {
        memset(want, 0, ALIGN);

        if (own_there[i])
            pattern(want, OWN_ID, (uint64_t)i * ALIGN, ALIGN);

        if (!at(h, i) || !ReadFile(h, got, ALIGN, &n, NULL) || n != ALIGN)
            fail("reading page %d of the file that has its space: error %lu", i, GetLastError());
        else if (memcmp(want, got, ALIGN))
            fail("page %d of the file that has its space (%s) reads back wrong", i,
                 own_there[i] ? "written" : "never written");
    }
}

int wmain(int argc, wchar_t** argv) {
    static writer w[THREADS];
    int i, j, r, rounds;
    uint64_t empty;
    wchar_t p[MAX_PATH];
    HANDLE own;

    if (argc != 4) {
        printf("usage: full <directory> <rounds> <seed>\n");

        return 2;
    }

    setvbuf(stdout, NULL, _IONBF, 0);

    dir = argv[1];
    rounds = _wtoi(argv[2]);
    seed = _wcstoui64(argv[3], NULL, 10);

    CreateDirectoryW(dir, NULL);

    for (i = 0; i < THREADS; i++) {
        w[i].nr = i;
        w[i].rng = (seed + 1) * 0x9E3779B97F4A7C15ull ^ (uint64_t)(i + 1) << 40;
        w[i].buf = VirtualAlloc(NULL, BUF, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
        w[i].back = VirtualAlloc(NULL, BUF, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);

        _snwprintf(p, MAX_PATH, L"%ls\\w%d", dir, i);

        if (!CreateDirectoryW(p, NULL) && GetLastError() != ERROR_ALREADY_EXISTS)
            fail("creating a directory: error %lu", GetLastError());
    }

    own = own_new();
    empty = free_space();

    for (r = 0; r < rounds && !failed; r++) {
        uint64_t kept = 0, before = free_space(), full, freed, sum = 0;
        int files = 0;

        all(fill, w);

        full = free_space();

        for (i = 0; i < THREADS; i++) {
            sum += w[i].written;
            files += w[i].count;
        }

        if (!failed)
            last_blocks(w[0].buf, r);

        if (!failed)
            own_write(own, w[0].buf, r, rounds);

        _snwprintf(p, MAX_PATH, L"%ls\\last%d", dir, r);
        DeleteFileW(p);

        if (!failed)
            all(check_and_free, w);

        freed = free_space();

        for (i = 0; i < THREADS; i++)
            for (j = 0; j < w[i].count; j++)
                kept += (w[i].files[j].size + ALIGN - 1) & ~(uint64_t)(ALIGN - 1);

        printf("round %d: %llu MB free, %llu MB written, %d files at \"disk full\" with %llu MB free, %llu MB after deleting half, with %llu MB in files\n", r + 1, (unsigned long long)(before >> 20), (unsigned long long)(sum >> 20), files, (unsigned long long)(full >> 20), (unsigned long long)(freed >> 20), (unsigned long long)(kept >> 20));

        if (!failed && sum < before / 2)
            fail("full after %llu MB, with %llu MB free before", (unsigned long long)(sum >> 20),
                 (unsigned long long)(before >> 20));

        if (!failed && freed <= full)
            fail("deleting half of the files freed nothing");

        /* (some for the metadata) */
        if (!failed && empty - freed > kept + kept / 16 + (16 << 20))
            fail("%llu MB are taken by files of %llu MB", (unsigned long long)((empty - freed) >> 20),
                 (unsigned long long)(kept >> 20));

        if (!failed)
            use_again(&w[0], freed / 2);
    }

    for (i = 0; i < THREADS; i++) /* what's left is still right */
        for (r = 0; r < w[i].count && !failed; r++)
            check_file(&w[i], &w[i].files[r]);

    own_check(own, w[0].buf, w[0].back);
    CloseHandle(own);
    printf("own space: %d pages written, %d refused\n", own_written, own_refused);

    if (!failed)
        printf("FULL_OK\n");

    return failed ? 1 : 0;
}
