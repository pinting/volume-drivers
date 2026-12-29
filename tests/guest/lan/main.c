// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Uses a directory both locally and through a network share at the same time. This runs in the
// Windows VM, which provides the share itself.
//
//     lan coherent <local dir> <share's dir> <seed> <seconds>
//         Does random writes, appends, size changes, renames and deletions for a few files. Each uses one of the two paths,
//         with handles that stay open as well as new ones. Reading a file through either path has to return what was last
//         written. The network client caches files for as long as the filesystem lets it, using oplocks. If it only has a
//         read cache it gets told about a change but nobody waits for it, so it may return old data for a moment. Prints
//         LAN_OK.
//     lan notify <local dir> <share's dir>
//         Checks that change notifications work through the share, so that a directory open in Explorer on another computer
//         shows new files immediately. Prints NOTIFY_OK.
//     lan oplocks <file>
//         Does what a background program does that wants to make way for others. It gets an oplock on the file, which is
//         broken when another program opens, replaces or deletes the file. The other program has to wait until the holder has
//         closed its handle, and then succeed. If a file is open twice, nobody can get an oplock that allows caching writes.
//         Prints OPLOCKS_OK, or OPLOCKS_NONE if the filesystem doesn't grant any.

#include "lan.h"

const wchar_t* dirs[2];
const char* const sides[2] = { "locally", "through the share" };

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc >= 4) {
        dirs[0] = argv[2];
        dirs[1] = argv[3];
    }

    if (argc == 6 && !wcscmp(argv[1], L"coherent"))
        return run_coherent(_wcstoui64(argv[4], NULL, 10), wcstoul(argv[5], NULL, 10));

    if (argc == 4 && !wcscmp(argv[1], L"notify"))
        return run_notify();

    if (argc == 3 && !wcscmp(argv[1], L"oplocks"))
        return run_oplocks(argv[2]);

    printf("usage: see lan/main.c\n");

    return 64;
}
