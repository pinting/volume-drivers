// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Whether what a thread has written stays, while others close the file or cut it short.

#include "race.h"

#define END (1 << 20)
#define WORDS 512 // in a page

static wchar_t path[MAX_PATH];
static volatile LONG written, cut;

static HANDLE open_file(DWORD access, DWORD disposition) {
    return CreateFileW(path, access, SHARE_ALL, NULL, disposition, 0, NULL);
}

static bool set_size(HANDLE h, uint64_t size) {
    FILE_END_OF_FILE_INFO end = { .EndOfFile.QuadPart = (LONGLONG)size };

    return SetFileInformationByHandle(h, FileEndOfFileInfo, &end, sizeof(end));
}

// Every thread writes in its own page of the file, and looks for that with another handle.
static DWORD WINAPI write_own_page(void* number) {
    for (uint64_t n = 1; !done && failures < MAX_FAILURES; n++) {
        uint64_t mine = n << 8 | (uintptr_t)number, found = 0;
        OVERLAPPED at = { .Offset = (DWORD)(uintptr_t)number * 8192 };
        HANDLE h = open_file(GENERIC_WRITE, OPEN_EXISTING);
        DWORD size = 0;

        if (h == INVALID_HANDLE_VALUE || !WriteFile(h, &mine, sizeof(mine), &size, &at))
            fail("written and closed: error %lu", GetLastError());

        if (h != INVALID_HANDLE_VALUE)
            CloseHandle(h);

        h = open_file(GENERIC_READ, OPEN_EXISTING);

        if (h == INVALID_HANDLE_VALUE || !ReadFile(h, &found, sizeof(found), &size, &at) || found != mine)
            fail("written and closed: write %llu is gone", n);

        if (h != INVALID_HANDLE_VALUE)
            CloseHandle(h);

        InterlockedIncrement(&written);
    }

    return 0;
}

// Writes a page behind the end: afterwards it's all there, or behind the end again.
static void write_behind(HANDLE h, uint64_t n) {
    OVERLAPPED at = { .Offset = END + (DWORD)(n % 64) * 65536 + 65536 };
    uint64_t page[WORDS], found[WORDS];
    DWORD size = 0;

    for (int i = 0; i < WORDS; i++)
        page[i] = n;

    if (!WriteFile(h, page, sizeof(page), &size, &at))
        fail("cut short: writing behind the end: error %lu", GetLastError());

    size = 0;

    if (!ReadFile(h, found, sizeof(found), &size, &at) && GetLastError() != ERROR_HANDLE_EOF)
        fail("cut short: write %llu can't be read: error %lu", n, GetLastError());

    for (DWORD i = 0; i < size / sizeof(found[0]); i++) {
        if (found[i] == n)
            continue;

        fail("cut short: write %llu is gone, though it's before the end", n);

        return;
    }
}

// One thread writes behind the end, all the others cut the file there.
static DWORD WINAPI cut_short(void* number) {
    HANDLE h = open_file(GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING);

    for (uint64_t n = 1; !done && failures < MAX_FAILURES; n++) {
        if (!number) {
            write_behind(h, n);

            continue;
        }

        if (!set_size(h, END + 100))
            fail("cut short: error %lu", GetLastError());

        InterlockedIncrement(&cut);
        Sleep(0);
    }

    CloseHandle(h);

    return 0;
}

static void run_on_file(LPTHREAD_START_ROUTINE run, DWORD milliseconds) {
    HANDLE h = open_file(GENERIC_WRITE, CREATE_ALWAYS);

    if (h == INVALID_HANDLE_VALUE || !set_size(h, END + 100)) {
        fail("making a file: error %lu", GetLastError());

        return;
    }

    CloseHandle(h);
    run_threads(run, milliseconds);
    DeleteFileW(path);
}

void check_written(DWORD milliseconds) {
    make_path(path, L"written.tmp");
    run_on_file(write_own_page, milliseconds);
    run_on_file(cut_short, milliseconds);
    printf("written and closed: %ld times; cut short: %ld times\n", written, cut);
}
