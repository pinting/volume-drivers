// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Threads that make, rename and delete junctions while others list their directory. To say where a
// name leads the driver has to look at the junction itself, which a rename or a delete has locked.
// If one of them locks the directory first and the other the junction, both wait forever.

#include "race.h"
#include <winioctl.h>

#define NAMES 24
#define TARGET L"\\??\\C:\\Windows"
#define SHOWN L"C:\\Windows"

typedef struct {
    DWORD tag;
    WORD length, reserved;
    WORD target_offset, target_length, shown_offset, shown_length;
    wchar_t text[64];
} junction_data;

static wchar_t folder[MAX_PATH];
static volatile LONG listings, junctions, wrong;

static void name_path(wchar_t* path, int thread, int number) {
    swprintf(path, MAX_PATH, L"%ls\\junction%d.%d", folder, thread, number);
}

static bool make_junction(const wchar_t* path) {
    junction_data data = { .tag = IO_REPARSE_TAG_MOUNT_POINT };
    DWORD size;
    bool ok;
    HANDLE h;

    if (!CreateDirectoryW(path, NULL))
        return false;

    data.target_length = sizeof(TARGET) - sizeof(wchar_t);
    data.shown_offset = sizeof(TARGET);
    data.shown_length = sizeof(SHOWN) - sizeof(wchar_t);
    memcpy(data.text, TARGET, sizeof(TARGET));
    memcpy((uint8_t*)data.text + sizeof(TARGET), SHOWN, sizeof(SHOWN));
    data.length = 4 * sizeof(WORD) + sizeof(TARGET) + sizeof(SHOWN);

    h = CreateFileW(path, GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return false;

    ok = DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &data, 2 * sizeof(DWORD) + data.length, NULL, 0, &size, NULL);
    CloseHandle(h);

    return ok;
}

static void list_junctions(void) {
    wchar_t pattern[MAX_PATH];
    WIN32_FIND_DATAW found;
    HANDLE find;

    swprintf(pattern, MAX_PATH, L"%ls\\*", folder);
    find = FindFirstFileExW(pattern, FindExInfoBasic, &found, FindExSearchNameMatch, NULL, FIND_FIRST_EX_LARGE_FETCH);

    if (find == INVALID_HANDLE_VALUE) {
        fail("listing junctions: error %lu", GetLastError());

        return;
    }

    do {
        if (found.dwFileAttributes & FILE_ATTRIBUTE_REPARSE_POINT && found.dwReserved0 != IO_REPARSE_TAG_MOUNT_POINT)
            InterlockedIncrement(&wrong);
    } while (FindNextFileW(find, &found));

    FindClose(find);
    InterlockedIncrement(&listings);
}

static DWORD WINAPI run_junctions(void* parameter) {
    int thread = (int)(uintptr_t)parameter;
    wchar_t path[MAX_PATH], renamed[MAX_PATH];

    for (int i = 0; !done; i = (i + 1) % NAMES) {
        if (thread % 2) {
            list_junctions();
            continue;
        }

        name_path(path, thread, i);
        name_path(renamed, thread, i + NAMES);

        if (!make_junction(path))
            fail("making a junction: error %lu", GetLastError());
        else if (!MoveFileW(path, renamed))
            fail("renaming a junction: error %lu", GetLastError());
        else if (!RemoveDirectoryW(renamed))
            fail("deleting a junction: error %lu", GetLastError());

        InterlockedIncrement(&junctions);
    }

    return 0;
}

void check_junctions(DWORD milliseconds) {
    make_path(folder, L"junctions");
    CreateDirectoryW(folder, NULL);

    run_threads(run_junctions, milliseconds);

    if (!RemoveDirectoryW(folder))
        fail("deleting the directory of the junctions: error %lu", GetLastError());

    printf("junctions made, renamed and deleted: %ld, listed meanwhile: %ld times, without their type: %ld\n", junctions, listings, wrong);
}
