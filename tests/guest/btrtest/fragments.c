// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests compression if the free space is fragmented (test B11).

#include "btrtest.h"

#define PIECE (128u << 10)
#define WRITE_SIZE (4u << 20)

typedef struct {
    const wchar_t* root;
    bool by_property; // use only the zstd property, without the flag
    uint64_t target;  // size of the file to compress
    uint8_t* buf;
    uint8_t* read_buf;
    unsigned long files, deleted, writes, failed, bad;
    DWORD full_error; // the error once the volume was full
} fragment_test;

// Fills the volume with 128 KiB files, so that all chunks are allocated.
static void fill_with_pieces(fragment_test* t) {
    wchar_t path[MAX_PATH];

    for (;; t->files++) {
        HANDLE h;
        bool written;

        swprintf(path, MAX_PATH, L"%ls\\frag\\%06lu", t->root, t->files);

        h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING | FILE_FLAG_WRITE_THROUGH,
                        NULL);

        if (h == INVALID_HANDLE_VALUE) {
            t->full_error = GetLastError();

            return;
        }

        fill_blocks(t->buf, PIECE, t->files, true);

        written = write_at(h, 0, t->buf, PIECE);
        t->full_error = GetLastError();

        CloseHandle(h);

        if (!written) {
            DeleteFileW(path);

            return;
        }
    }
}

// Deletes every other file, so that the free space is in pieces of 128 KiB.
static void delete_every_other(fragment_test* t) {
    wchar_t path[MAX_PATH];

    for (unsigned long i = 0; i < t->files; i += 2) {
        swprintf(path, MAX_PATH, L"%ls\\frag\\%06lu", t->root, i);

        if (DeleteFileW(path))
            t->deleted++;
    }

    commit(t->root); // makes the space that was freed usable
}

static void compress_folder(fragment_test* t) {
    wchar_t path[MAX_PATH];
    btrfs_set_inode_info change = { .compression_type = BTRFS_COMPRESS_ZSTD, .compression_type_changed = TRUE };
    btrfs_inode_info info;
    HANDLE dir;

    swprintf(path, MAX_PATH, L"%ls\\packed", t->root);

    dir = open_path(path, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);

    read_inode_info(dir, &info);

    if (!t->by_property) {
        change.flags = info.flags | INODE_COMPRESS;
        change.flags_changed = TRUE;
    }

    write_inode_info(dir, &change);
    CloseHandle(dir);
}

static void fill_part(fragment_test* t, uint64_t offset) {
    fill_blocks(t->buf, WRITE_SIZE, offset / SECTOR + 1, false);

    if (t->by_property && offset == 0)
        // start with data that can't be compressed, like the header of a disk image
        fill_blocks(t->buf, PIECE, 7, true);
}

static void write_parts(fragment_test* t, HANDLE h) {
    for (uint64_t offset = 0; offset < t->target; offset += WRITE_SIZE) {
        fill_part(t, offset);

        t->writes++;

        if (!write_at(h, offset, t->buf, WRITE_SIZE) && !t->failed++)
            printf("FRAGCOMP write at %llu failed: error %lu\n", (unsigned long long)offset, GetLastError());
    }

    if (!FlushFileBuffers(h))
        die("FlushFileBuffers big.bin");
}

static void compare_parts(fragment_test* t, HANDLE h) {
    for (uint64_t offset = 0; offset < t->target; offset += WRITE_SIZE) {
        DWORD got;

        fill_part(t, offset);

        if (read_at(h, offset, t->read_buf, WRITE_SIZE, &got) && got == WRITE_SIZE &&
            !memcmp(t->buf, t->read_buf, WRITE_SIZE))
            continue;

        if (!t->bad++)
            printf("FRAGCOMP read at %llu differs\n", (unsigned long long)offset);
    }
}

int run_fragcomp(int argc, wchar_t** argv) {
    fragment_test t = { .root = argv[0], .by_property = !wcscmp(argv[1], L"prop") };
    btrfs_inode_info info;
    ULARGE_INTEGER available;
    wchar_t path[MAX_PATH];
    HANDLE h;

    t.buf = VirtualAlloc(NULL, WRITE_SIZE, MEM_COMMIT, PAGE_READWRITE);
    t.read_buf = VirtualAlloc(NULL, WRITE_SIZE, MEM_COMMIT, PAGE_READWRITE);

    swprintf(path, MAX_PATH, L"%ls\\frag", t.root);
    CreateDirectoryW(path, NULL);
    swprintf(path, MAX_PATH, L"%ls\\packed", t.root);
    CreateDirectoryW(path, NULL);
    fill_with_pieces(&t);
    delete_every_other(&t);
    compress_folder(&t);

    if (!GetDiskFreeSpaceExW(t.root, &available, NULL, NULL))
        die("GetDiskFreeSpaceEx");

    // compressed, this uses an eighth of the free space
    t.target = (available.QuadPart / 4) & ~(uint64_t)(WRITE_SIZE - 1);

    swprintf(path, MAX_PATH, L"%ls\\packed\\big.bin", t.root);

    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING |
                    FILE_FLAG_WRITE_THROUGH, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("creating big.bin");

    write_parts(&t, h);
    compare_parts(&t, h);
    read_inode_info(h, &info);
    CloseHandle(h);

    printf("FRAGCOMP files=%lu (error %lu) deleted=%lu free=%llu written=%llu writes=%lu failed=%lu bad=%lu "
           "size=%llu/%llu/%llu/%llu flags=%llx\n", t.files, (unsigned long)t.full_error, t.deleted,
           (unsigned long long)available.QuadPart, (unsigned long long)(t.writes - t.failed) * WRITE_SIZE, t.writes,
           t.failed, t.bad, (unsigned long long)info.disk_size_uncompressed, (unsigned long long)info.disk_size_zlib,
           (unsigned long long)info.disk_size_lzo, (unsigned long long)info.disk_size_zstd,
           (unsigned long long)info.flags);

    if (t.failed || t.bad || t.full_error != ERROR_DISK_FULL)
        return 1;

    // Most of it has to be compressed with zstd. Any uncompressed part didn't get smaller.
    if (info.disk_size_zstd <= info.disk_size_uncompressed || info.flags & INODE_NOCOMPRESS)
        return 1;

    printf("FRAGCOMP_OK\n");

    return 0;
}
