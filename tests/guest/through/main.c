// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Changes that are to be on the disk when the call returns, for test F33: FlushFileBuffers, FILE_FLAG_WRITE_THROUGH,
// MOVEFILE_WRITE_THROUGH. The test copies the disk after each, without what was only in its cache, and looks at the
// copies later.
//
//   through prepare FOLDER    the files as they are before, flushed with their volume
//   through CHANGE FOLDER     makes one change, and prints THROUGH_OK
//   through check FOLDER      for each change: "CHANGE: done", "not done" or "damaged"
//   through list              the changes, in the order in which they are to be made

#include "through.h"

static void flush_volume(wchar_t letter) {
    wchar_t path[] = L"\\\\.\\X:";
    HANDLE h;

    path[4] = letter;

    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0,
                    NULL);

    if (h == INVALID_HANDLE_VALUE || !FlushFileBuffers(h))
        fail("flushing the volume");

    CloseHandle(h);
}

static void prepare(void) {
    static const wchar_t* const names[] = {
        L"overwrite", L"in_place", L"append", L"truncate", L"rename", L"tmp", L"replace", L"delete", L"time",
    };

    for (size_t i = 0; i < ARRAYSIZE(names); i++) {
        HANDLE h = open_file(names[i], GENERIC_WRITE, CREATE_NEW, 0);

        write_version(h, names[i], 0, 0, OLD_SIZE);

        if (!FlushFileBuffers(h))
            fail("FlushFileBuffers");

        CloseHandle(h);
    }
}

static void check(void) {
    static const char* const states[] = { [NOT_DONE] = "not done", [DONE] = "done", [DAMAGED] = "damaged" };

    for (size_t i = 0; i < change_count; i++)
        printf("%ls: %s\n", changes[i].name, states[changes[i].look()]);
}

static bool make(const wchar_t* name) {
    for (size_t i = 0; i < change_count; i++) {
        if (wcscmp(name, changes[i].name))
            continue;

        changes[i].make();

        return true;
    }

    return false;
}

int wmain(int argc, wchar_t** argv) {
    setvbuf(stdout, NULL, _IONBF, 0);

    if (argc == 2 && !wcscmp(argv[1], L"list")) {
        for (size_t i = 0; i < change_count; i++)
            printf("%ls\n", changes[i].name);

        return 0;
    }

    if (argc != 3) {
        printf("usage: see through/main.c\n");

        return 2;
    }

    set_folder(argv[2]);

    if (!wcscmp(argv[1], L"check")) {
        check();

        return 0;
    }

    if (!wcscmp(argv[1], L"prepare")) {
        prepare();
        flush_volume(argv[2][0]);
    } else if (!make(argv[1])) {
        printf("FAIL no such change\n");

        return 2;
    }

    printf("THROUGH_OK\n");

    return 0;
}
