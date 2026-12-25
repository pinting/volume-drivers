// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// e4diag: WinExt4's diagnostics, through its control device \\.\WinExt4 (administrators).
//
//   e4diag stats    driver counters (mounted volumes, outstanding pool allocations, errors)
//   e4diag log      the driver's debug log since the last read
//   e4diag volumes  the mounted ext4 volumes, one per line: volume GUID path, the disk and
//                   partition number under it, drive letters and mount points, label
//   e4diag perf CMD runs CMD (a command line) and prints where WinExt4's time went meanwhile:
//                   IRPs by major function, fast I/O, the core's synchronous device I/O
//   e4diag walk DIR the tree under DIR in the manifest format of the host's e4walk (path,
//                   type, perm, uid, gid, inode, size, crc32c/->target/major,minor,
//                   user xattrs, mtime, links), read through the Windows APIs: the VM tests
//                   compare it with what the core reads from the same image on the host
//
// Exit codes: 0 success, 1 usage, 2 the driver isn't loaded, 3 other errors.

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
