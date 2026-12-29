// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Queries the name of a file while others are renaming, overwriting and deleting it. Virus scanners
// do this all the time.

#include "race.h"

// this includes the terminating null, which Windows doesn't write
typedef struct {
    FILE_NAME_INFO info;
    wchar_t rest[MAX_PATH];
} long_name;

static wchar_t paths[2][MAX_PATH];
static volatile LONG asked;

// Creates a stream and then overwrites the file, which deletes the stream again.
static void overwrite(void) {
    wchar_t stream[MAX_PATH + 4];
    DWORD size;
    HANDLE h;

    swprintf(stream, ARRAYSIZE(stream), L"%ls:s", paths[0]);

    h = CreateFileW(stream, GENERIC_WRITE, SHARE_ALL, NULL, OPEN_ALWAYS, 0, NULL);

    if (h != INVALID_HANDLE_VALUE) {
        WriteFile(h, "race", 4, &size, NULL);
        CloseHandle(h);
    }

    h = CreateFileW(paths[0], GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);
}

static bool is_name(const long_name* name, const wchar_t* path) {
    const wchar_t* want = path + 2; // skip the drive letter and colon

    return name->info.FileNameLength == wcslen(want) * sizeof(wchar_t) &&
           !memcmp(name->info.FileName, want, name->info.FileNameLength);
}

// Queries the name of a file until it gets deleted.
static void ask(HANDLE h) {
    for (int i = 0; i < 50; i++) {
        long_name name = { 0 };

        if (!GetFileInformationByHandleEx(h, FileNameInfo, &name, sizeof(name) - sizeof(wchar_t)))
            return;

        InterlockedIncrement(&asked);

        if (!wcsncmp(name.info.FileName, L"\\$Extend\\$Deleted\\", 18))
            return; // this is the name that NTFS returns after that

        if (is_name(&name, paths[0]) || is_name(&name, paths[1]))
            continue;

        fail("a file's name, while it's renamed: \"%ls\" (%lu bytes)", name.info.FileName, name.info.FileNameLength);

        return;
    }
}

static DWORD WINAPI use_names(void* p) {
    int number = (int)(uintptr_t)p;

    while (!done && failures < MAX_FAILURES) {
        HANDLE h;

        switch (number) {
            case 0:
                overwrite();

                break;
            case 1:
                MoveFileExW(paths[0], paths[1], MOVEFILE_REPLACE_EXISTING);
                MoveFileExW(paths[1], paths[0], MOVEFILE_REPLACE_EXISTING);

                break;
            case 2:
                DeleteFileW(paths[asked & 1]);
                Sleep(0);

                break;
            default:
                h = CreateFileW(paths[number & 1], GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

                if (h == INVALID_HANDLE_VALUE)
                    break;

                ask(h);
                CloseHandle(h);
        }
    }

    return 0;
}

void check_names(DWORD milliseconds) {
    make_path(paths[0], L"n.tmp");
    swprintf(paths[1], MAX_PATH, L"%ls\\%0150d.tmp", directory, 0);
    run_threads(use_names, milliseconds);
    DeleteFileW(paths[0]);
    DeleteFileW(paths[1]);
    printf("asked for its name: %ld times\n", asked);

    if (thread_count > 3 && asked < 1000)
        fail("hardly any name was given");
}
