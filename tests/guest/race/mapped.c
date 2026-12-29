// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks that a file can be truncated even if somebody maps it for a moment, as virus scanners do.

#include "race.h"

#define SIZE 65536
#define SHORTER 4096

typedef enum { CUT, SET_ALLOCATION, OVERWRITE, ACTION_COUNT } action;

static const char* const action_names[] = { "cutting short", "setting the allocation of", "overwriting" };

static wchar_t path[MAX_PATH];
static HANDLE is_mapped;

static HANDLE open_file(DWORD access, DWORD disposition) {
    return CreateFileW(path, access, SHARE_ALL, NULL, disposition, 0, NULL);
}

static DWORD WINAPI map_for(void* milliseconds) {
    HANDLE h = open_file(GENERIC_READ, OPEN_EXISTING);
    HANDLE section = CreateFileMappingW(h, NULL, PAGE_READONLY, 0, 0, NULL);
    volatile char* view = section ? MapViewOfFile(section, FILE_MAP_READ, 0, 0, 0) : NULL;

    if (!view || view[0] != 'r')
        fail("mapping a file: error %lu", GetLastError());

    SetEvent(is_mapped);
    Sleep((DWORD)(uintptr_t)milliseconds);

    if (view)
        UnmapViewOfFile((const void*)view);

    if (section)
        CloseHandle(section);

    CloseHandle(h);

    return 0;
}

// Truncates the file in one of several ways, and returns the error.
static DWORD shorten(HANDLE h, action how) {
    FILE_END_OF_FILE_INFO end = { .EndOfFile.QuadPart = SHORTER };
    FILE_ALLOCATION_INFO allocation = { .AllocationSize.QuadPart = SHORTER };
    HANDLE again;

    switch (how) {
        case CUT:
            return SetFileInformationByHandle(h, FileEndOfFileInfo, &end, sizeof(end)) ? 0 : GetLastError();
        case SET_ALLOCATION:
            return SetFileInformationByHandle(h, FileAllocationInfo, &allocation, sizeof(allocation)) ? 0
                                                                                                      : GetLastError();
        default:
            again = open_file(GENERIC_WRITE, CREATE_ALWAYS);

            if (again == INVALID_HANDLE_VALUE)
                return GetLastError();

            CloseHandle(again);

            return 0;
    }
}

static void check_action(action how, DWORD milliseconds, bool can_be_cut) {
    static char content[SIZE];
    HANDLE h = open_file(GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS), mapper;
    LONGLONG want = SIZE;
    LARGE_INTEGER size = { 0 };
    DWORD done_size, error;

    memset(content, 'r', sizeof(content));

    if (h == INVALID_HANDLE_VALUE || !WriteFile(h, content, sizeof(content), &done_size, NULL)) {
        fail("making a file to map: error %lu", GetLastError());

        return;
    }

    if (can_be_cut)
        want = how == OVERWRITE ? 0 : SHORTER;

    mapper = CreateThread(NULL, 0, map_for, (void*)(uintptr_t)milliseconds, 0, NULL);

    WaitForSingleObject(is_mapped, INFINITE);

    error = shorten(h, how);

    GetFileSizeEx(h, &size);

    if (!error != can_be_cut || size.QuadPart != want)
        fail("%s a file that's mapped for %lu ms: error %lu, its size is %lld", action_names[how], milliseconds, error,
             size.QuadPart);

    WaitForSingleObject(mapper, INFINITE);
    CloseHandle(mapper);
    CloseHandle(h);
}

// can_wait means that the filesystem waits for a moment in case the mapping goes away.
void check_mapped(bool can_wait) {
    make_path(path, L"mapped.tmp");

    is_mapped = CreateEventW(NULL, FALSE, FALSE, NULL);

    for (int i = 0; i < ACTION_COUNT; i++) {
        if (can_wait)
            check_action((action)i, 30, true);

        check_action((action)i, 2000, false);
    }

    DeleteFileW(path);
}
