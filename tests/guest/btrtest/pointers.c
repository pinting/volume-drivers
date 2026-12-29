// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests FSCTL_GET_RETRIEVAL_POINTERS.

#include "btrtest.h"

static int problems;

static void report(const char* format, ...) {
    va_list args;

    va_start(args, format);
    printf("RPOINTERS ");
    vprintf(format, args);
    printf("\n");
    va_end(args);

    problems++;
}

// Returns the number of clusters needed for the file's size.
static int64_t count_clusters(HANDLE h, const wchar_t* path) {
    wchar_t root[4] = { path[0], L':', L'\\', 0 };
    DWORD sectors, bytes, free_clusters, clusters;
    LARGE_INTEGER size;
    int64_t cluster;

    if (!GetFileSizeEx(h, &size) || !GetDiskFreeSpaceW(root, &sectors, &bytes, &free_clusters, &clusters))
        die("sizes");

    cluster = (int64_t)sectors * bytes;

    return (size.QuadPart + cluster - 1) / cluster;
}

// Gets all runs at once, and checks that they're in order and cover the whole file.
static void check_all(HANDLE h, int64_t clusters, RETRIEVAL_POINTERS_BUFFER* all, DWORD size) {
    STARTING_VCN_INPUT_BUFFER start = { 0 };
    int64_t vcn;
    DWORD ret;

    if (!DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &start, sizeof(start), all, size, &ret, NULL))
        die("FSCTL_GET_RETRIEVAL_POINTERS");

    if (ret != offsetof(RETRIEVAL_POINTERS_BUFFER, Extents) + all->ExtentCount * sizeof(all->Extents[0]))
        report("%lu runs in %lu bytes", all->ExtentCount, ret);

    vcn = all->StartingVcn.QuadPart;

    if (vcn != 0)
        report("starts at VCN %lld", (long long)vcn);

    for (DWORD i = 0; i < all->ExtentCount; i++) {
        int64_t next = all->Extents[i].NextVcn.QuadPart;

        if (next <= vcn)
            report("run %lu goes back: %lld after %lld", i, (long long)next, (long long)vcn);

        vcn = next;
    }

    if (vcn < clusters)
        report("runs end at VCN %lld, before the end of the file (%lld clusters)", (long long)vcn, (long long)clusters);
}

// Gets two runs at a time, starting from the end of the previous ones. They have to be the same.
static void check_two_at_a_time(HANDLE h, const RETRIEVAL_POINTERS_BUFFER* all) {
    uint8_t buf[sizeof(RETRIEVAL_POINTERS_BUFFER) + sizeof(LARGE_INTEGER) * 2];
    RETRIEVAL_POINTERS_BUFFER* two = (RETRIEVAL_POINTERS_BUFFER*)buf;
    STARTING_VCN_INPUT_BUFFER start = { 0 };
    DWORD i = 0, ret;

    for (;;) {
        BOOL last = DeviceIoControl(h, FSCTL_GET_RETRIEVAL_POINTERS, &start, sizeof(start), buf, sizeof(buf), &ret,
                                    NULL);

        DWORD error = last ? 0 : GetLastError();

        if (error == ERROR_HANDLE_EOF && i == all->ExtentCount)
            return;

        if (!last && error != ERROR_MORE_DATA) {
            report("at VCN %lld: error %lu after %lu runs of %lu", (long long)start.StartingVcn.QuadPart, error, i,
                   all->ExtentCount);

            return;
        }

        for (DWORD k = 0; k < two->ExtentCount; k++, i++) {
            if (i >= all->ExtentCount || memcmp(&two->Extents[k], &all->Extents[i], sizeof(all->Extents[i]))) {
                report("run %lu differs two at a time", i);

                return;
            }

            start.StartingVcn = two->Extents[k].NextVcn;
        }

        if (last && i != all->ExtentCount)
            report("two at a time: %lu runs of %lu", i, all->ExtentCount);

        if (last || two->ExtentCount == 0)
            return;
    }
}

int run_rpointers(int argc, wchar_t** argv) {
    static uint64_t buf[1 << 17];
    RETRIEVAL_POINTERS_BUFFER* all = (RETRIEVAL_POINTERS_BUFFER*)buf;
    HANDLE h = open_path(argv[0], FILE_READ_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);

    check_all(h, count_clusters(h, argv[0]), all, sizeof(buf));
    check_two_at_a_time(h, all);
    CloseHandle(h);
    printf("RPOINTERS runs=%lu\n", all->ExtentCount);

    if (problems)
        return 1;

    printf("RPOINTERS_OK\n");

    return 0;
}
