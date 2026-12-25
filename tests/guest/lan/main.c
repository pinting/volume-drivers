// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// A folder that is shared in the network, used through the share and locally at the same time
// (runs in the Windows VM; the share is this computer's own).
//
//   lan coherent <local dir> <share's dir> <seed> <seconds>
//       Random writes, appends, size changes, renames and deletions of a few files, each through
//       one of the two paths, with handles that stay open and with new ones; what's read through
//       either of them has to be the last thing written. The network client caches files for as
//       long as the file system lets it (oplocks): with a read cache it's told of a change, but
//       not waited for, so what the client reads may be old for a moment. Prints LAN_OK.
//
//   lan notify <local dir> <share's dir>
//       A folder open in Explorer on another computer shows new files at once: change
//       notifications arrive through the share. Prints NOTIFY_OK.
//
//   lan oplocks <file>
//       What a background program does that wants to give way to others: an oplock on the file is
//       granted, and broken by another program that opens, replaces or deletes the file, which
//       waits until the holder has closed its handle, and then succeeds. A file that's open twice
//       gets no oplock that lets one side cache writes. Prints OPLOCKS_OK, or
//       OPLOCKS_NONE if the file system grants none.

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
