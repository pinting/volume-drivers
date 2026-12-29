// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests holes, truncation, deep extent trees, and files of more than 4 GiB with 1 KiB blocks and of
// up to 16 TiB (test E5).

#include "e4test.h"

static void expect_zeros(HANDLE h, uint64_t off, DWORD len, const char* what) {
    uint8_t* zeros = calloc(1, len);

    expect_at(h, off, zeros, len, what);
    free(zeros);
}

static void set_size(HANDLE h, LONGLONG size, const char* what) {
    LARGE_INTEGER li = { .QuadPart = size };

    if (!SetFilePointerEx(h, li, NULL, FILE_BEGIN) || !SetEndOfFile(h))
        die(what);
}

static void control(HANDLE h, DWORD code, void* in, DWORD inlen, void* out, DWORD outlen, DWORD* ret,
                    const char* what) {
    if (!DeviceIoControl(h, code, in, inlen, out, outlen, ret, NULL))
        die(what);
}

// Gets the allocated ranges within the first size bytes. Returns the number of ranges.
static int allocated(HANDLE h, LONGLONG size, FILE_ALLOCATED_RANGE_BUFFER* ranges, int max) {
    FILE_ALLOCATED_RANGE_BUFFER q = { .FileOffset.QuadPart = 0, .Length.QuadPart = size };
    DWORD ret;

    control(h, FSCTL_QUERY_ALLOCATED_RANGES, &q, sizeof(q), ranges, max * sizeof(*ranges), &ret,
            "FSCTL_QUERY_ALLOCATED_RANGES");

    return (int)(ret / sizeof(*ranges));
}

static bool has_hole(HANDLE h, DWORD* extents) {
    STARTING_VCN_INPUT_BUFFER start = { 0 };
    union {
        RETRIEVAL_POINTERS_BUFFER pointers;
        uint8_t room[8192];
    } out;

    DWORD ret;

    control(h, FSCTL_GET_RETRIEVAL_POINTERS, &start, sizeof(start), &out, sizeof(out), &ret,
            "FSCTL_GET_RETRIEVAL_POINTERS");

    *extents = out.pointers.ExtentCount;

    for (DWORD i = 0; i < *extents; i++)
        if (out.pointers.Extents[i].Lcn.QuadPart == -1)
            return true;

    return false;
}

static void check_holes(HANDLE h) {
    enum { total = 4 << 20 };
    static const struct { uint64_t from, to; } holes[] = {
        { 64 << 10, 512 << 10 },
        { (1 << 20) + 4096, (2 << 20) - 4096 },
        { (3 << 20) + 123, (3 << 20) + 131072 + 777 }, // unaligned at both ends
    };

    FILE_ALLOCATED_RANGE_BUFFER ranges[32];
    uint8_t* model = malloc(total);
    DWORD ret, extents;
    int count;

    control(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &ret, "FSCTL_SET_SPARSE");
    fill_pattern(model, total, 77);
    write_at(h, 0, model, total, "write punched.bin");

    for (size_t i = 0; i < ARRAYSIZE(holes); i++) {
        FILE_ZERO_DATA_INFORMATION zero = {
            .FileOffset.QuadPart = (LONGLONG)holes[i].from,
            .BeyondFinalZero.QuadPart = (LONGLONG)holes[i].to,
        };

        control(h, FSCTL_SET_ZERO_DATA, &zero, sizeof(zero), NULL, 0, &ret, "FSCTL_SET_ZERO_DATA");
        memset(model + holes[i].from, 0, holes[i].to - holes[i].from);
    }

    count = allocated(h, total, ranges, ARRAYSIZE(ranges));

    if (count < 3)
        fail("allocated ranges count=%d (expected holes)", count);

    if (!has_hole(h, &extents))
        fail("retrieval pointers showed no holes");

    expect_at(h, 0, model, total, "punched.bin");
    free(model);
    printf("FILES_HOLES_OK ranges=%d extents=%lu\n", count, extents);
}

// Checks that a file can't be truncated to less than what is mapped.
static void check_mapped(HANDLE h) {
    HANDLE mapping = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    void* view = mapping ? MapViewOfFile(mapping, FILE_MAP_READ, 0, 0, 0) : NULL;
    LARGE_INTEGER size = { .QuadPart = 50000 };

    if (!view)
        die("mapping trunc.bin");

    SetFilePointerEx(h, size, NULL, FILE_BEGIN);

    if (SetEndOfFile(h))
        fail("truncated while user-mapped");

    UnmapViewOfFile(view);
    CloseHandle(mapping);
}

static void check_truncate(HANDLE h) {
    uint8_t* pattern = malloc(300000);

    fill_pattern(pattern, 300000, 88);
    write_at(h, 0, pattern, 300000, "write trunc");
    set_size(h, 100003, "shrink to the middle of a block");
    set_size(h, 200000, "grow 200000");
    expect_at(h, 0, pattern, 100003, "what was kept");
    expect_zeros(h, 100003, 200000 - 100003, "past the old end");
    check_mapped(h);
    set_size(h, 0, "shrink 0");
    write_at(h, 0, pattern, 30, "write 30");
    set_size(h, 50000, "grow 50000");
    expect_at(h, 0, pattern, 30, "the 30 bytes");
    expect_zeros(h, 30, 50000 - 30, "after the 30 bytes");
    free(pattern);
    printf("FILES_TRUNC_OK\n");
}

static void check_frag(HANDLE h) {
    uint8_t blk[4096];

    for (int i = 0; i < 1500; i++) {
        fill_pattern(blk, 4096, 1000 + i);
        write_at(h, (uint64_t)i * 8192, blk, 4096, "write frag");
    }

    FlushFileBuffers(h);

    for (int i = 0; i < 1500; i++) {
        fill_pattern(blk, 4096, 1000 + i);
        expect_at(h, (uint64_t)i * 8192, blk, 4096, "frag data");

        if (i < 1499)
            expect_zeros(h, (uint64_t)i * 8192 + 4096, 4096, "frag hole");
    }

    printf("FILES_FRAG_OK\n");
}

// Checks that data written to a hole is reported as allocated even while it's only in the cache.
static void check_ranges(HANDLE h) {
    enum { at = 1 << 20, len = 65536 };
    FILE_ALLOCATED_RANGE_BUFFER r[8];
    uint8_t pat[len];
    bool found = false;

    set_size(h, 4 << 20, "growing ranges.bin");
    memset(pat, 0x5a, len);
    write_at(h, at, pat, len, "write ranges.bin");

    int n = allocated(h, 4 << 20, r, 8);

    for (int i = 0; i < n; i++)
        found |= r[i].FileOffset.QuadPart <= at && r[i].FileOffset.QuadPart + r[i].Length.QuadPart >= at + len;

    if (!found) {
        fail("the data just written is a hole (%d ranges)", n);
    }

    printf("FILES_RANGES_OK\n");
}

// Writes some text to a few places in a large file, with holes in between.
static void check_far(HANDLE h, const uint64_t* off, const char* const* text, int n) {
    for (int i = 0; i < n; i++)
        write_at(h, off[i], text[i], (DWORD)strlen(text[i]), "write far");

    FlushFileBuffers(h);

    for (int i = 0; i < n; i++) {
        expect_at(h, off[i], text[i], (DWORD)strlen(text[i]), text[i]);

        if (i > 0)
            expect_zeros(h, off[i] / 2 + 4096, 16, "between them");
    }
}

static void check_big1k(HANDLE h) {
    check_far(h, (const uint64_t[]){ 0, (4ULL << 30) + (64ULL << 20) }, (const char* const[]){ "HEAD4G", "TAIL4G" }, 2);
    printf("FILES_BIG1K_OK\n");
}

static void check_16t(HANDLE h) {
    DWORD ret;

    DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &ret, NULL);
    check_far(h, (const uint64_t[]){ 0, 8ULL << 40, (1ULL << 44) - (64ULL << 10) },
              (const char* const[]){ "HEAD16T", "MID08TB", "TAIL16T" }, 3);

    printf("FILES_16T_OK\n");
}

int run_files(int argc, wchar_t** argv) {
    static const struct {
        const wchar_t *mode, *file;
        void (*run)(HANDLE h);
    } modes[] = {
        { L"holes", L"punched.bin", check_holes },   { L"truncate", L"trunc.bin", check_truncate },
        { L"frag", L"winfrag.bin", check_frag },     { L"ranges", L"ranges.bin", check_ranges },
        { L"big1k", L"big4g.bin", check_big1k },     { L"16t", L"max16t.bin", check_16t },
    };

    for (size_t i = 0; i < sizeof(modes) / sizeof(modes[0]); i++)
        if (!wcscmp(argv[1], modes[i].mode)) {
            wchar_t path[PATH_SIZE];
            HANDLE h = open_file(join(path, argv[0], modes[i].file), GENERIC_READ | GENERIC_WRITE, 0, CREATE_ALWAYS, 0);

            modes[i].run(h);
            CloseHandle(h);

            return 0;
        }

    fprintf(stderr, "unknown files mode %ls\n", argv[1]);

    return 1;
}
