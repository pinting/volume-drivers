// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// e4diag shows diagnostics for WinExt4, using its control device \\.\WinExt4. Only administrators
// can use it.
//
//     e4diag stats    driver counters (mounted volumes, pool allocations, errors)
//     e4diag log      the driver's debug log since the last time it was read
//     e4diag volumes  the mounted ext4 volumes, one per line: volume GUID path, disk and partition number, drive letters
//                     and mount points, label
//     e4diag perf CMD runs CMD (a command line) and prints where WinExt4 spent its time: IRPs by major function, fast I/O,
//                     and synchronous device I/O of the core
//     e4diag walk DIR the tree below DIR in the same format as e4walk on the host (path, type, perm, uid, gid, inode, size,
//                     crc32c/->target/major,minor, user xattrs, mtime, links). This is read using the Windows API. The VM
//                     tests compare it with what the core reads from the same image on the host.
//
// Exit codes: 0 for success, 1 for an invalid command line, 2 if the driver isn't loaded, 3 for
// other errors.

#include "e4diag.h"

HANDLE open_driver(void) {
    HANDLE h = CreateFileW(L"\\\\.\\WinExt4", GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0,
                           NULL);

    if (h == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "can't open \\\\.\\WinExt4: error %lu (is winext4 loaded?)\n", GetLastError());
        exit(2);
    }

    return h;
}

bool query_stats(HANDLE driver, winext4_stats* stats) {
    DWORD done;

    if (DeviceIoControl(driver, IOCTL_WINEXT4_GET_STATS, NULL, 0, stats, sizeof(*stats), &done, NULL) &&
        done == sizeof(*stats))
        return true;

    fprintf(stderr, "IOCTL_WINEXT4_GET_STATS: error %lu (an older driver?)\n", GetLastError());

    return false;
}

static int print_stats(void) {
    HANDLE driver = open_driver();
    winext4_stats stats;

    if (!query_stats(driver, &stats))
        return OTHER_ERROR;

    printf("version=%s\nmounted=%u\nvolume_devices=%u\nself_test_failures=%u\n", stats.version_string, stats.mounted,
           stats.volume_devices, stats.self_test_failures);

    printf("pool_allocations=%lld\npool_bytes=%lld\n", stats.pool_allocations, stats.pool_bytes);

    printf("corruption_errors=%llu\nio_errors=%llu\ntrim_ranges=%llu\n", stats.corruption_errors, stats.io_errors,
           stats.trim_ranges);

    CloseHandle(driver);

    return 0;
}

static int print_log(void) {
    static char text[65536];
    HANDLE driver = open_driver();
    bool more = true;

    while (more) {
        DWORD length;

        more = !DeviceIoControl(driver, IOCTL_WINEXT4_READ_LOG, NULL, 0, text, sizeof(text), &length, NULL);

        if (more && GetLastError() != ERROR_MORE_DATA) {
            fprintf(stderr, "IOCTL_WINEXT4_READ_LOG: error %lu\n", GetLastError());

            return OTHER_ERROR;
        }

        fwrite(text, 1, length, stdout);
    }

    CloseHandle(driver);

    return 0;
}

int wmain(int argc, wchar_t** argv) {
    if (argc >= 3 && !wcscmp(argv[1], L"perf"))
        return measure_command();

    if (argc == 2 && !wcscmp(argv[1], L"volumes"))
        return list_volumes();

    if (argc == 3 && !wcscmp(argv[1], L"walk"))
        return walk(argv[2]);

    if (argc == 2 && !wcscmp(argv[1], L"stats"))
        return print_stats();

    if (argc == 2 && !wcscmp(argv[1], L"log"))
        return print_log();

    fprintf(stderr, "usage: e4diag stats | log | volumes | walk DIR | perf COMMAND...\n");

    return 1;
}
