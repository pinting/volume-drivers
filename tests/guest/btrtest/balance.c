// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "btrtest.h"

// Waits for a balance, device removal or shrinking to finish, and returns its status. If stop is
// set, it's stopped as soon as it has found the chunks to move.
NTSTATUS wait_balance(HANDLE h, bool stop) {
    btrfs_query_balance q;

    for (;;) {
        check(ctl(h, FSCTL_BTRFS_QUERY_BALANCE, NULL, 0, &q, sizeof(q)), "FSCTL_BTRFS_QUERY_BALANCE");

        if (!(q.status & (BTRFS_BALANCE_RUNNING | BTRFS_BALANCE_PAUSED)))
            return q.status & BTRFS_BALANCE_ERROR ? q.error : STATUS_SUCCESS;

        if (stop && q.total_chunks) {
            printf("STOPPED with %llu of %llu chunks left\n", (unsigned long long)q.chunks_left,
                   (unsigned long long)q.total_chunks);

            ctl(h, FSCTL_BTRFS_STOP_BALANCE, NULL, 0, NULL, 0); // this fails if it has just finished

            stop = false;
        }

        Sleep(stop ? 1 : 200);
    }
}

static uint64_t find_profile(const wchar_t* name) {
    static const struct {
        const wchar_t* name;
        uint64_t type;
    } profiles[] = {
        { L"raid0", 0x8 },    { L"raid1", 0x10 },  { L"dup", 0x20 },      { L"raid10", 0x40 },
        { L"raid5", 0x80 },   { L"raid6", 0x100 }, { L"raid1c3", 0x200 }, { L"raid1c4", 0x400 },
        { L"single", BTRFS_AVAIL_ALLOC_BIT_SINGLE },
    };

    for (size_t i = 0; i < ARRAYSIZE(profiles); i++) {
        if (!wcscmp(name, profiles[i].name))
            return profiles[i].type;
    }

    check(STATUS_INVALID_PARAMETER, "unknown profile");

    return 0;
}

void balance(const wchar_t* letter, const wchar_t* profile) {
    HANDLE h = open_root(letter);
    btrfs_start_balance b = { 0 };

    for (int i = 0; i < 3; i++) {
        b.opts[i].flags = BTRFS_BALANCE_OPTS_ENABLED;

        if (profile) {
            b.opts[i].flags |= BTRFS_BALANCE_OPTS_CONVERT;
            b.opts[i].convert = find_profile(profile);
        }
    }

    check(ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0), "FSCTL_BTRFS_START_BALANCE");
    check(wait_balance(h, false), "balance");
    CloseHandle(h);
}

int run_balance(int argc, wchar_t** argv) {
    balance(argv[0], argc >= 2 ? argv[1] : NULL);
    printf("BALANCE_OK\n");

    return 0;
}

int run_balusage(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    int from = _wtoi(argv[1]);
    int to = _wtoi(argv[2]);
    HANDLE h = open_root(letter);
    btrfs_start_balance b = { 0 };
    btrfs_query_balance q;

    for (int i = 0; i < 3; i++) {
        b.opts[i].flags = BTRFS_BALANCE_OPTS_ENABLED | BTRFS_BALANCE_OPTS_USAGE;
        b.opts[i].usage_start = (uint8_t)from;
        b.opts[i].usage_end = (uint8_t)to;
    }

    check(ctl(h, FSCTL_BTRFS_START_BALANCE, &b, sizeof(b), NULL, 0), "FSCTL_BTRFS_START_BALANCE");

    // the total isn't known until it has looked at all of the chunks
    uint64_t total = 0;

    do {
        check(ctl(h, FSCTL_BTRFS_QUERY_BALANCE, NULL, 0, &q, sizeof(q)), "FSCTL_BTRFS_QUERY_BALANCE");

        if (q.status & BTRFS_BALANCE_RUNNING && q.total_chunks > total)
            total = q.total_chunks;

        Sleep(1);
    } while (q.status & (BTRFS_BALANCE_RUNNING | BTRFS_BALANCE_PAUSED));

    if (q.status & BTRFS_BALANCE_ERROR)
        check(q.error, "balance");

    printf("BALUSAGE chunks=%llu\nBALUSAGE_OK\n", (unsigned long long)total);

    return 0;
}
