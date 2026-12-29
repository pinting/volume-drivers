// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Threads that list a directory using the same handle, each with its own pattern. There's no
// telling what these return. But as the pattern belongs to the handle, a driver that lets two
// threads replace it at the same time frees it twice, which crashes Windows.

#include "race.h"
#include <winternl.h>

#define FILES 40
#define RESTART TRUE
#define NAMES_INFORMATION 12 // FileNamesInformation

NTSTATUS NTAPI NtQueryDirectoryFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG, ULONG,
                                    BOOLEAN, PUNICODE_STRING, BOOLEAN);

static HANDLE listed;
static volatile LONG listings;

static DWORD WINAPI list(void* parameter) {
    static const wchar_t* const patterns[] = { L"*1*", L"listed*", L"*.no such name, and a longer pattern", L"listed7" };
    HANDLE event = CreateEventW(NULL, TRUE, FALSE, NULL);
    unsigned int turn = (unsigned int)(uintptr_t)parameter;
    uint8_t names[1024];

    while (!done) {
        UNICODE_STRING pattern;
        IO_STATUS_BLOCK result;
        NTSTATUS status;

        RtlInitUnicodeString(&pattern, patterns[turn++ % ARRAYSIZE(patterns)]);

        status = NtQueryDirectoryFile(listed, event, NULL, NULL, &result, names, sizeof(names), NAMES_INFORMATION, FALSE,
                                      &pattern, RESTART);

        if (status == STATUS_PENDING)
            WaitForSingleObject(event, INFINITE);

        InterlockedIncrement(&listings);
    }

    CloseHandle(event);

    return 0;
}

void check_listed(DWORD milliseconds) {
    wchar_t folder[MAX_PATH], path[MAX_PATH];

    make_path(folder, L"listed");
    CreateDirectoryW(folder, NULL);

    for (int i = 0; i < FILES; i++) {
        swprintf(path, MAX_PATH, L"%ls\\listed%d", folder, i);
        CloseHandle(CreateFileW(path, GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL));
    }

    // Windows serializes calls for the same handle, unless it was opened for asynchronous I/O.
    listed = CreateFileW(folder, FILE_LIST_DIRECTORY, SHARE_ALL, NULL, OPEN_EXISTING,
                         FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OVERLAPPED, NULL);

    if (listed == INVALID_HANDLE_VALUE) {
        fail("opening the directory to list: error %lu", GetLastError());

        return;
    }

    run_threads(list, milliseconds);
    CloseHandle(listed);

    for (int i = 0; i < FILES; i++) {
        swprintf(path, MAX_PATH, L"%ls\\listed%d", folder, i);

        if (!DeleteFileW(path))
            fail("deleting %ls after the listings: error %lu", path, GetLastError());
    }

    RemoveDirectoryW(folder);
    printf("listed through one handle: %ld times\n", listings);
}
