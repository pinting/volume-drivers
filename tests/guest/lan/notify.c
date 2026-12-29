// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks change notifications through the share.

#include "lan.h"

// Creates a file on one side, and returns the time in ms until the other side was notified.
static ULONGLONG wait_for_new_file(int watched, int round) {
    wchar_t path[MAX_PATH];
    HANDLE watch = FindFirstChangeNotificationW(dirs[watched], TRUE, FILE_NOTIFY_CHANGE_FILE_NAME), h;
    ULONGLONG start, waited;

    if (watch == INVALID_HANDLE_VALUE) {
        printf("FAIL watching: error %lu\n", GetLastError());
        exit(1);
    }

    Sleep(50);
    swprintf(path, MAX_PATH, L"%ls\\note%d.txt", dirs[!watched], round);

    start = GetTickCount64();
    h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);

    if (h == INVALID_HANDLE_VALUE) {
        printf("FAIL round %d: creating a file: error %lu\n", round, GetLastError());
        exit(1);
    }

    CloseHandle(h);

    if (WaitForSingleObject(watch, 5000) != WAIT_OBJECT_0) {
        printf("FAIL round %d: no notification within 5 s of a new file (%s)\n", round, sides[watched]);
        exit(1);
    }

    waited = GetTickCount64() - start;

    FindCloseChangeNotification(watch);
    DeleteFileW(path);

    return waited;
}

int run_notify(void) {
    ULONGLONG latest = 0;

    // watch the share while making changes locally, and the other way round
    for (int i = 0; i < 20; i++) {
        ULONGLONG waited = wait_for_new_file(!(i & 1), i);

        latest = max(latest, waited);
    }

    printf("NOTIFY_OK within %llu ms\n", latest);

    return 0;
}
