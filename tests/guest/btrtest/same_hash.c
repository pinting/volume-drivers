// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests an extent with hundreds of references from the same file, of which four have the same hash
// (test B31).

#include "btrtest.h"

#define PIECE (64u << 10)
#define PLACES 200 // so many references don't fit into the extent's item, even after a balance

// The hash of a reference is the CRC-32C of the inode and the offset. Two offsets have the same
// hash if they differ by a multiple of the CRC's polynomial.
#define POLYNOMIAL 0x105EC76F1ull
#define FIRST (1ull << 30)

static const uint64_t same_hash[] = {
    FIRST, FIRST ^ (POLYNOMIAL << 12), FIRST ^ (POLYNOMIAL << 13), FIRST ^ (POLYNOMIAL << 12) ^ (POLYNOMIAL << 13)
};

typedef struct {
    const wchar_t* letter;
    HANDLE from, to;
    uint8_t *data, *other, *zeros, *got;
} same_hash_test;

static HANDLE open_file_of(const same_hash_test* t, const wchar_t* name, DWORD disposition) {
    wchar_t path[32];

    swprintf(path, 32, L"%lc:\\%ls", t->letter[0], name);

    return open_path(path, GENERIC_READ | GENERIC_WRITE, disposition);
}

static void open_files(same_hash_test* t, DWORD disposition) {
    t->from = open_file_of(t, L"one", disposition);
    t->to = open_file_of(t, L"many", disposition);
}

static void close_files(same_hash_test* t) {
    CloseHandle(t->from);
    CloseHandle(t->to);
}

static void refer(const same_hash_test* t, uint64_t offset) {
    check(clone_range(t->from, 0, t->to, offset, PIECE), "FSCTL_DUPLICATE_EXTENTS_TO_FILE");
}

static void put(HANDLE h, uint64_t offset, const uint8_t* data, uint32_t length) {
    if (!write_at(h, offset, data, length))
        die("writing");
}

static void expect_data(const same_hash_test* t, HANDLE h, uint64_t offset, const uint8_t* want, uint32_t length) {
    DWORD got;

    if (read_at(h, offset, t->got, length, &got) && got == length && !memcmp(t->got, want, length))
        return;

    fprintf(stderr, "FAIL %u bytes at %llx: error %lu, or not what was written\n", length, (unsigned long long)offset,
            GetLastError());
    exit(2);
}

static void expect_places(const same_hash_test* t) {
    expect_data(t, t->from, 0, t->data, PIECE);

    for (uint64_t i = 1; i <= PLACES; i++) {
        expect_data(t, t->to, i * PIECE * 2, t->data, PIECE);
    }
}

static void make_files(same_hash_test* t) {
    FILE_END_OF_FILE_INFO eof = { .EndOfFile.QuadPart = 1ll << 46 };
    DWORD ret;

    open_files(t, CREATE_ALWAYS);
    put(t->from, 0, t->data, PIECE);

    if (!DeviceIoControl(t->to, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &ret, NULL))
        die("FSCTL_SET_SPARSE");

    if (!SetFileInformationByHandle(t->to, FileEndOfFileInfo, &eof, sizeof(eof)))
        die("FileEndOfFileInfo");

    commit(t->letter);
}

// The first two of the four are added in one commit, and the others in a commit each. One of them
// counts twice, as overwriting the middle of an extent splits it into two extents of the file.
static void add_references(same_hash_test* t) {
    make_files(t);

    for (uint64_t i = 1; i <= PLACES; i++) {
        refer(t, i * PIECE * 2);
    }

    commit(t->letter);
    refer(t, same_hash[0]);
    refer(t, same_hash[1]);
    commit(t->letter);
    refer(t, same_hash[2]);
    commit(t->letter);
    refer(t, same_hash[3]);
    commit(t->letter);
    put(t->to, same_hash[1] + PIECE / 4, t->other, PIECE / 4);
    commit(t->letter);
    expect_places(t);

    expect_data(t, t->to, same_hash[0], t->data, PIECE);
    expect_data(t, t->to, same_hash[1], t->data, PIECE / 4);
    expect_data(t, t->to, same_hash[1] + PIECE / 4, t->other, PIECE / 4);
    expect_data(t, t->to, same_hash[1] + PIECE / 2, t->data + PIECE / 2, PIECE / 2);
    expect_data(t, t->to, same_hash[2], t->data, PIECE);
    expect_data(t, t->to, same_hash[3], t->data, PIECE);
}

// Removes the first and the third, and adds the first one again. By then the ones with the same
// hash are no longer next to each other.
static void change_references(same_hash_test* t) {
    FILE_ZERO_DATA_INFORMATION zero = { .FileOffset.QuadPart = (LONGLONG)same_hash[0],
                                        .BeyondFinalZero.QuadPart = (LONGLONG)same_hash[0] + PIECE };
    DWORD ret;

    open_files(t, OPEN_EXISTING);

    if (!DeviceIoControl(t->to, FSCTL_SET_ZERO_DATA, &zero, sizeof(zero), NULL, 0, &ret, NULL))
        die("FSCTL_SET_ZERO_DATA");

    commit(t->letter);
    put(t->to, same_hash[2], t->other, PIECE);
    commit(t->letter);

    expect_data(t, t->to, same_hash[0], t->zeros, PIECE);

    refer(t, same_hash[0]);
    commit(t->letter);
    put(t->to, same_hash[1], t->other, PIECE);
    commit(t->letter);
    expect_places(t);

    expect_data(t, t->to, same_hash[0], t->data, PIECE);
    expect_data(t, t->to, same_hash[1], t->other, PIECE);
    expect_data(t, t->to, same_hash[2], t->other, PIECE);
    expect_data(t, t->to, same_hash[3], t->data, PIECE);
}

static void drop_references(same_hash_test* t) {
    wchar_t path[8];

    swprintf(path, 8, L"%lc:\\many", t->letter[0]);
    posix_delete(path);
    commit(t->letter);

    t->from = open_file_of(t, L"one", OPEN_EXISTING);
    t->to = INVALID_HANDLE_VALUE;

    expect_data(t, t->from, 0, t->data, PIECE);
}

int run_samehash(int argc, wchar_t** argv) {
    same_hash_test t = { .letter = argv[0], .data = malloc(PIECE), .other = malloc(PIECE), .zeros = calloc(1, PIECE),
                         .got = malloc(PIECE) };

    if (!t.data || !t.other || !t.zeros || !t.got)
        die("memory");

    fill_blocks(t.data, PIECE, 1, true);
    fill_blocks(t.other, PIECE, 2, true);

    if (!wcscmp(argv[1], L"add"))
        add_references(&t);
    else if (!wcscmp(argv[1], L"change"))
        change_references(&t);
    else
        drop_references(&t);

    close_files(&t);
    printf("SAMEHASH_OK\n");

    return 0;
}
