// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The small files, which are all in the same directory.

#include "fsbench.h"

#define CONTENT_SEED 0xA1B2C3D4E5F60718ull

static const wchar_t* get_path(const wchar_t* dir, const wchar_t* prefix, int number) {
    static wchar_t paths[2][MAX_PATH];
    static int next;
    wchar_t* path = paths[next++ % 2];

    swprintf(path, MAX_PATH, L"%ls\\%ls%05d.dat", dir, prefix, number);

    return path;
}

int create_small(const wchar_t* dir) {
    static uint8_t data[SMALL_SIZE];

    fill_pattern(data, sizeof(data), CONTENT_SEED);

    for (int i = 0; i < SMALL_COUNT; i++) {
        HANDLE h = CreateFileW(get_path(dir, L"f", i), GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL,
                               NULL);
        DWORD done;

        if (h == INVALID_HANDLE_VALUE)
            fail("small create");

        if (!WriteFile(h, data, SMALL_SIZE, &done, NULL) || done != SMALL_SIZE)
            fail("small write");

        CloseHandle(h);
    }

    return SMALL_COUNT;
}

int list_small(const wchar_t* dir) {
    WIN32_FIND_DATAW entry;
    wchar_t pattern[MAX_PATH];
    HANDLE find;
    int count = 0;

    swprintf(pattern, MAX_PATH, L"%ls\\*", dir);

    find = FindFirstFileExW(pattern, FindExInfoBasic, &entry, FindExSearchNameMatch, NULL, FIND_FIRST_EX_LARGE_FETCH);

    if (find == INVALID_HANDLE_VALUE)
        fail("FindFirstFile");

    do
        count++;
    while (FindNextFileW(find, &entry));

    FindClose(find);

    // this includes "." and ".."
    if (count != SMALL_COUNT + 2) {
        fprintf(stderr, "FSBENCH_ERROR: enumerated %d entries, expected %d\n", count, SMALL_COUNT + 2);
        exit(1);
    }

    return SMALL_COUNT;
}

int query_small(const wchar_t* dir) {
    for (int i = 0; i < SMALL_COUNT; i++) {
        WIN32_FILE_ATTRIBUTE_DATA attributes;

        if (!GetFileAttributesExW(get_path(dir, L"f", i), GetFileExInfoStandard, &attributes) ||
            attributes.nFileSizeLow != SMALL_SIZE)
            fail("GetFileAttributesEx");
    }

    return SMALL_COUNT;
}

int read_small(const wchar_t* dir) {
    static _Alignas(4096) uint8_t data[SMALL_SIZE];
    static uint8_t expected[SMALL_SIZE];

    fill_pattern(expected, sizeof(expected), CONTENT_SEED);

    for (int i = 0; i < SMALL_COUNT; i++) {
        const wchar_t* path = get_path(dir, L"f", i);
        HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);
        DWORD done;

        if (h == INVALID_HANDLE_VALUE)
            fail("small open");

        if (!ReadFile(h, data, SMALL_SIZE, &done, NULL) || done != SMALL_SIZE)
            fail("small read");

        CloseHandle(h);

        if (memcmp(data, expected, SMALL_SIZE)) {
            fprintf(stderr, "FSBENCH_ERROR: %ls reads back wrong\n", path);
            exit(1);
        }
    }

    return SMALL_COUNT;
}

int rename_small(const wchar_t* dir) {
    for (int i = 0; i < SMALL_COUNT; i++)
        if (!MoveFileExW(get_path(dir, L"f", i), get_path(dir, L"r", i), 0))
            fail("rename");

    return SMALL_COUNT;
}

int rename_small_and_back(const wchar_t* dir) {
    for (int i = 0; i < SMALL_COUNT; i++) {
        const wchar_t* path = get_path(dir, L"f", i);
        const wchar_t* renamed = get_path(dir, L"r", i);

        if (!MoveFileExW(path, renamed, 0) || !MoveFileExW(renamed, path, 0))
            fail("rename");
    }

    return SMALL_COUNT;
}

int delete_small(const wchar_t* dir, const wchar_t* prefix) {
    for (int i = 0; i < SMALL_COUNT; i++)
        if (!DeleteFileW(get_path(dir, prefix, i)))
            fail("small delete");

    return SMALL_COUNT;
}
