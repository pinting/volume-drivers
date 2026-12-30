// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests sending what makes the driver put a lot into its buffer at once, or too much (test B46).

#include "btrtest.h"

#define LONG_NAME 85 // of characters that take three bytes each in UTF-8, so 255 bytes
#define LONG_DEPTH 260 // over 65535 bytes in total, which is the longest path that fits into a stream

static wchar_t path[32700];

static const wchar_t* in(const wchar_t* dir, const wchar_t* format, ...) {
    int len = swprintf(path, ARRAYSIZE(path), L"\\\\?\\%ls\\", dir);
    va_list ap;

    va_start(ap, format);
    vswprintf(path + len, ARRAYSIZE(path) - len, format, ap);
    va_end(ap);

    return path;
}

static void put_blocks(const wchar_t* name, uint32_t count) {
    HANDLE h = open_path(name, GENERIC_WRITE, CREATE_ALWAYS);
    uint8_t block[SECTOR];

    for (uint32_t i = 0; i < count; i++) {
        fill_blocks(block, sizeof(block), 46000000 + i, true);

        if (!write_at(h, (uint64_t)i * SECTOR, block, sizeof(block)))
            die("writing the blocks");
    }

    CloseHandle(h);
}

static void make_first(const wchar_t* dir, uint32_t pieces, uint32_t folders) {
    wchar_t file[300];

    put_blocks(in(dir, L"source"), pieces);

    if (!CreateDirectoryW(in(dir, L"hash"), NULL))
        die("creating the directory");

    // two pairs of names with the same CRC-32C
    put_text(in(dir, L"hash\\n2bishm8"), "old");
    put_text(in(dir, L"hash\\nfp6ag4s"), "stays");
    put_text(in(dir, L"hash\\nite6uj3"), "old");

    for (uint32_t i = 0; i < folders; i++) {
        if (!CreateDirectoryW(in(dir, L"d%u", i), NULL))
            die("creating the directories");
    }

    // it's newer than all of the directories, so they can only be deleted after it
    swprintf(file, ARRAYSIZE(file), L"\\\\?\\%ls\\linked", dir);
    put_text(file, "in every directory");

    for (uint32_t i = 0; i < folders; i++) {
        if (!CreateHardLinkW(in(dir, L"d%u\\link", i), file, NULL))
            die("creating the links");
    }
}

static void make_second(const wchar_t* dir, uint32_t pieces, uint32_t folders) {
    HANDLE from = open_path(in(dir, L"source"), GENERIC_READ, OPEN_EXISTING);
    HANDLE to = open_path(in(dir, L"clones"), GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);
    LARGE_INTEGER size = { .QuadPart = (LONGLONG)pieces * SECTOR };

    if (!SetFilePointerEx(to, size, NULL, FILE_BEGIN) || !SetEndOfFile(to))
        die("setting the size");

    // backwards, so that none of them can be combined
    for (uint32_t i = 0; i < pieces; i++)
        check(clone_range(from, (uint64_t)(pieces - 1 - i) * SECTOR, to, (uint64_t)i * SECTOR, SECTOR), "FSCTL_DUPLICATE_EXTENTS_TO_FILE");

    CloseHandle(from);
    CloseHandle(to);

    if (!DeleteFileW(in(dir, L"hash\\n2bishm8")) || !DeleteFileW(in(dir, L"hash\\nite6uj3")))
        die("deleting the files");

    put_text(in(dir, L"hash\\nxhi4wg2"), "new");
    put_text(in(dir, L"hash\\nite6uj3"), "new too");

    for (uint32_t i = 0; i < folders; i++) {
        if (!DeleteFileW(in(dir, L"d%u\\link", i)) || !RemoveDirectoryW(in(dir, L"d%u", i)))
            die("deleting the directories");
    }

    if (!DeleteFileW(in(dir, L"linked")))
        die("deleting the file");
}

int run_crowd(int argc, wchar_t** argv) {
    uint32_t pieces = (uint32_t)_wtoi(argv[2]), folders = (uint32_t)_wtoi(argv[3]);

    if (!wcscmp(argv[1], L"first"))
        make_first(argv[0], pieces, folders);
    else
        make_second(argv[0], pieces, folders);

    printf("CROWD_OK\n");

    return 0;
}

int run_longpath(int argc, wchar_t** argv) {
    size_t len = (size_t)swprintf(path, ARRAYSIZE(path), L"\\\\?\\%ls", argv[0]);

    for (int i = 0; i < LONG_DEPTH; i++) {
        path[len++] = '\\';

        for (int j = 0; j < LONG_NAME; j++)
            path[len++] = 0x4e00 + i;

        path[len] = 0;

        if (!CreateDirectoryW(path, NULL))
            die("creating the directories");
    }

    printf("LONGPATH_OK\n");

    return 0;
}
