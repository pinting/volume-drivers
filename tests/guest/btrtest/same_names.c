// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests hundreds of names with the same hash in one directory (test B59). They share an item, which
// can't be larger than a block. So at some point there's no room for another one.

#include "btrtest.h"

#define LENGTH 64  // of each name
#define NAMES 1000 // more than there's room for

static uint32_t crc32c(const char* p, size_t n) {
    uint32_t crc = 0;

    while (n--) {
        crc ^= (uint8_t)*p++;

        for (int i = 0; i < 8; i++)
            crc = crc >> 1 ^ (crc & 1 ? 0x82f63b78 : 0);
    }

    return crc;
}

// Changing b to c at some place always changes the hash by the same bits, whatever the rest of the
// name is. So this looks for sets of places whose changes cancel each other out. Each combination of
// such sets then gives another name with the hash of bbb...
static int find_sets(uint64_t* sets) {
    uint32_t bits[32] = { 0 };
    uint64_t made_of[32] = { 0 };
    int count = 0;

    for (int i = 0; i < LENGTH; i++) {
        char change[LENGTH] = { 0 };
        uint64_t set = 1ull << i;
        uint32_t left;
        int bit;

        change[i] = 'b' ^ 'c';
        left = crc32c(change, LENGTH);

        for (bit = 31; bit >= 0 && left; bit--) {
            if (!(left >> bit & 1))
                continue;

            if (!bits[bit]) {
                bits[bit] = left;
                made_of[bit] = set;
                break;
            }

            left ^= bits[bit];
            set ^= made_of[bit];
        }

        if (!left)
            sets[count++] = set;
    }

    return count;
}

static void get_name(const uint64_t* sets, int number, wchar_t* name) {
    uint64_t places = 0;

    for (int i = 0; number >> i; i++) {
        if (number >> i & 1)
            places ^= sets[i];
    }

    for (int i = 0; i < LENGTH; i++)
        name[i] = places >> i & 1 ? 'c' : 'b';

    name[LENGTH] = 0;
}

static DWORD create(const wchar_t* path) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);
    DWORD err = h == INVALID_HANDLE_VALUE ? GetLastError() : 0;

    CloseHandle(h);

    return err;
}

static void expect_full(bool done, const char* what) {
    DWORD err = done ? 0 : GetLastError();

    if (done || err != ERROR_FILE_SYSTEM_LIMITATION) {
        printf("FAIL %s: error %lu\n", what, err);

        faults++;
    }
}

int run_samenames(int argc, wchar_t** argv) {
    wchar_t path[MAX_PATH], other[MAX_PATH], name[LENGTH + 1];
    size_t start = (size_t)swprintf(path, MAX_PATH, L"%ls\\", argv[0]);
    uint64_t sets[LENGTH];
    int count = 0, streams = 0;
    DWORD err = 0;

    if (find_sets(sets) < 12)
        check(STATUS_UNSUCCESSFUL, "finding names");

    while (count < NAMES && !err) {
        get_name(sets, count, path + start);

        err = create(path);
        count += !err;
    }

    printf("SAMENAMES files=%d error=%lu\n", count, err);

    if (count < 30 || err != ERROR_FILE_SYSTEM_LIMITATION)
        faults++;

    // path is the first one without room
    swprintf(other, MAX_PATH, L"%ls\\other", argv[0]);
    put_text(other, "other");
    expect_full(MoveFileW(other, path), "renaming a file");
    expect_full(CreateHardLinkW(path, other, NULL), "a link");
    expect_full(CreateDirectoryW(path, NULL), "a directory");

    // deleting one makes room for another
    get_name(sets, 0, name);
    swprintf(other, MAX_PATH, L"%ls\\%ls", argv[0], name);

    if (!DeleteFileW(other) || create(path))
        die("replacing a name");

    // each stream could need almost the whole item
    swprintf(other, MAX_PATH, L"%ls\\other:", argv[0]);

    for (int i = 0; i < 3; i++) {
        size_t n = wcslen(argv[0]) + wcslen(L"\\other:");
        static char data[8000];
        HANDLE h;
        DWORD put;

        get_name(sets, i, other + n);

        h = CreateFileW(other, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);

        if (h == INVALID_HANDLE_VALUE) {
            expect_full(false, "a stream");

            continue;
        }

        memset(data, 'a' + i, sizeof(data));

        if (!WriteFile(h, data, sizeof(data), &put, NULL))
            die("writing a stream");

        CloseHandle(h);

        streams++;
    }

    if (streams != 1) {
        printf("FAIL %d streams with the same hash\n", streams);

        faults++;
    }

    if (!faults)
        printf("SAMENAMES_OK\n");

    return faults != 0;
}
