// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// How long the first commit after a snapshot takes when every block of a big file has been written on
// its own, both before and after the snapshot (test B65).

#include "btrtest.h"

static double seconds_since(LARGE_INTEGER start) {
    LARGE_INTEGER now, frequency;

    QueryPerformanceCounter(&now);
    QueryPerformanceFrequency(&frequency);

    return (double)(now.QuadPart - start.QuadPart) / (double)frequency.QuadPart;
}

// Every other block first, then the ones between them, so that no two blocks become one extent.
static void write_blocks(HANDLE h, uint32_t blocks, uint64_t seed) {
    uint8_t* block = VirtualAlloc(NULL, SECTOR, MEM_COMMIT, PAGE_READWRITE);

    if (!block)
        die("VirtualAlloc");

    for (uint32_t pass = 0; pass < 2; pass++) {
        for (uint32_t i = pass; i < blocks; i += 2) {
            fill_blocks(block, SECTOR, seed + i, true);

            if (!write_at(h, (uint64_t)i * SECTOR, block, SECTOR))
                die("writing a block");
        }
    }

    VirtualFree(block, 0, MEM_RELEASE);
}

int run_snapcommit(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    uint32_t blocks = wcstoul(argv[1], NULL, 10);
    wchar_t path[MAX_PATH];
    HANDLE dir, subvol, h;
    LARGE_INTEGER start;
    double plain, shared;

    swprintf(path, MAX_PATH, L"%lc:\\", letter[0]);
    make_subvolume(path, L"pieces");
    dir = open_path(path, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    swprintf(path, MAX_PATH, L"%lc:\\pieces\\file.bin", letter[0]);
    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, FILE_FLAG_NO_BUFFERING, NULL);
    if (h == INVALID_HANDLE_VALUE)
        die("creating the file");

    write_blocks(h, blocks, 1);
    commit(letter);

    // for comparison, the same without a snapshot
    write_blocks(h, blocks, 1000000);
    QueryPerformanceCounter(&start);
    commit(letter);
    plain = seconds_since(start);

    swprintf(path, MAX_PATH, L"%lc:\\pieces", letter[0]);
    subvol = open_path(path, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
    check(snapshot_by_handle(dir, subvol, L"before"), "FSCTL_BTRFS_CREATE_SNAPSHOT");
    CloseHandle(subvol);

    write_blocks(h, blocks, 2000000);
    QueryPerformanceCounter(&start);
    commit(letter);
    shared = seconds_since(start);

    CloseHandle(h);
    CloseHandle(dir);

    printf("SNAPCOMMIT plain=%.2f shared=%.2f\nSNAPCOMMIT_OK\n", plain, shared);

    return 0;
}
