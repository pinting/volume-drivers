// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Writes 4 MiB files until the volume is full.

#include "fsx.h"

#define FILE_SIZE (4u << 20)

static const wchar_t* dir;
static uint64_t seed;
static uint8_t *buf, *want;

static const wchar_t* make_path(uint64_t i) {
    static wchar_t path[MAX_PATH];

    swprintf(path, MAX_PATH, L"%ls\\fill%05llu.bin", dir, (unsigned long long)i);

    return path;
}

static void prepare(wchar_t** argv) {
    dir = argv[0];
    seed = _wcstoui64(argv[1], NULL, 10);
    buf = malloc(FILE_SIZE);
    want = malloc(FILE_SIZE);

    if (!buf || !want)
        die("alloc");
}

static bool is_right(uint64_t i) {
    HANDLE h = CreateFileW(make_path(i), GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    size_t got;

    if (h == INVALID_HANDLE_VALUE) {
        printf("MISSING fill file %llu\n", (unsigned long long)i);

        return false;
    }

    got = read_at(h, 0, buf, FILE_SIZE, "read fill file");

    CloseHandle(h);
    make_bytes(seed, 7000000 + i, want, FILE_SIZE);

    if (got == FILE_SIZE && !memcmp(buf, want, FILE_SIZE))
        return true;

    printf("CORRUPT fill file %llu (%llu bytes)\n", (unsigned long long)i, (unsigned long long)got);

    return false;
}

static int count_bad(uint64_t files) {
    int bad = 0;

    for (uint64_t i = 0; i < files; i++)
        bad += !is_right(i);

    return bad;
}

// Writes file i and returns the resulting error. If it was only partly written, deletes the file.
static DWORD write_file(uint64_t i) {
    HANDLE h = CreateFileW(make_path(i), GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);
    DWORD done, error = 0;

    if (h == INVALID_HANDLE_VALUE)
        return GetLastError();

    make_bytes(seed, 7000000 + i, buf, FILE_SIZE);

    if (!WriteFile(h, buf, FILE_SIZE, &done, NULL) || !FlushFileBuffers(h))
        error = GetLastError();
    else if (done != FILE_SIZE)
        error = ERROR_WRITE_FAULT;

    CloseHandle(h);

    if (error)
        DeleteFileW(make_path(i));

    return error;
}

int run_fill(int argc, wchar_t** argv) {
    uint64_t files = 0;
    DWORD error;
    int bad = 0;

    prepare(argv);
    CreateDirectoryW(dir, NULL);

    while (!(error = write_file(files))) {
        files++;

        if (files > 100000) {
            printf("volume never filled up\n");

            return 1;
        }
    }

    printf("FILLED files=%llu bytes=%llu error=%lu\n", (unsigned long long)files, (unsigned long long)files * FILE_SIZE,
           error);

    if (error != ERROR_DISK_FULL && error != ERROR_HANDLE_DISK_FULL) {
        printf("UNEXPECTED error %lu when the volume filled up\n", error);

        bad++;
    }

    bad += count_bad(files);

    printf("FILL_%s\n", bad ? "BAD" : "OK");

    return bad ? 1 : 0;
}

int run_verifyfill(int argc, wchar_t** argv) {
    uint64_t files = 0;
    int bad;

    prepare(argv);

    while (GetFileAttributesW(make_path(files)) != INVALID_FILE_ATTRIBUTES)
        files++;

    bad = count_bad(files);

    printf("VERIFY files=%llu bad=%d\n", (unsigned long long)files, bad);

    return bad ? 1 : 0;
}
