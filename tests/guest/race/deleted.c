// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks that the space of a deleted file becomes free, even if several threads close it at the
// same moment.

#include "race.h"

#define SIZE (1 << 20)
#define TOLERATED (8 * SIZE) // for the filesystem's own use
#define POSIX_DELETE 3       // FILE_DISPOSITION_FLAG_DELETE | FILE_DISPOSITION_FLAG_POSIX_SEMANTICS
#define POSIX_REPLACE 3      // FILE_RENAME_FLAG_REPLACE_IF_EXISTS | FILE_RENAME_FLAG_POSIX_SEMANTICS
#define DISPOSITION_EX ((FILE_INFO_BY_HANDLE_CLASS)21)
#define RENAME_EX ((FILE_INFO_BY_HANDLE_CLASS)22)

typedef enum { DELETED_BY_ALL, DELETED_BY_ONE, REPLACED, WAYS } way;

static const char* const way_names[] = { "all delete it", "one deletes it", "another file replaces it" };

static wchar_t path[MAX_PATH], other[MAX_PATH];
static SYNCHRONIZATION_BARRIER start, opened, closed;
static way now;

static void make_file(const wchar_t* name) {
    static uint8_t data[SIZE] __attribute__((aligned(4096)));
    HANDLE h = CreateFileW(name, GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);
    DWORD size;

    memset(data, 'd', sizeof(data));

    if (h == INVALID_HANDLE_VALUE || !WriteFile(h, data, SIZE, &size, NULL))
        fail("deleted: making a file: error %lu", GetLastError());

    CloseHandle(h);
}

static void delete_by_handle(HANDLE h) {
    DWORD flags = POSIX_DELETE;

    // it might have been deleted already
    if (!SetFileInformationByHandle(h, DISPOSITION_EX, &flags, sizeof(flags)) && GetLastError() != ERROR_ACCESS_DENIED)
        fail("deleted: error %lu", GetLastError());
}

static void replace(void) {
    struct { FILE_RENAME_INFO info; wchar_t more[MAX_PATH]; } name = { 0 };
    HANDLE h = CreateFileW(other, DELETE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    name.info.Flags = POSIX_REPLACE;
    name.info.FileNameLength = (DWORD)(wcslen(path) * sizeof(wchar_t));
    wcscpy(name.info.FileName, path);

    if (!SetFileInformationByHandle(h, RENAME_EX, &name, sizeof(name)))
        fail("replaced: error %lu", GetLastError());

    CloseHandle(h);
}

static DWORD WINAPI close_together(void* number) {
    while (true) {
        HANDLE h;

        EnterSynchronizationBarrier(&start, 0);

        if (done)
            return 0;

        h = CreateFileW(path, GENERIC_READ | DELETE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

        if (h == INVALID_HANDLE_VALUE)
            fail("deleted: opening it: error %lu", GetLastError());

        EnterSynchronizationBarrier(&opened, 0);

        if (now == DELETED_BY_ALL || (now == DELETED_BY_ONE && !number))
            delete_by_handle(h);
        else if (now == REPLACED && !number)
            replace();

        CloseHandle(h);
        EnterSynchronizationBarrier(&closed, 0);
    }
}

static int64_t read_free_space(void) {
    ULARGE_INTEGER space = { 0 };

    if (!GetDiskFreeSpaceExW(directory, NULL, NULL, &space))
        fail("deleted: reading the free space: error %lu", GetLastError());

    return (int64_t)space.QuadPart;
}

// The space only becomes free after a while, when the filesystem does its next commit.
static void check_space(int64_t before, unsigned rounds) {
    int64_t missing = 0;

    for (int i = 0; i < 90; i++) {
        missing = before - read_free_space();

        if (missing <= TOLERATED)
            return;

        Sleep(1000);
    }

    fail("deleted: %s: %lld MiB aren't free again after %u files of 1 MiB", way_names[now], missing >> 20, rounds);
}

static void delete_for(DWORD milliseconds) {
    ULONGLONG end = GetTickCount64() + milliseconds;
    int64_t before = read_free_space();
    unsigned rounds = 0;

    for (; GetTickCount64() < end && failures < MAX_FAILURES; rounds++) {
        make_file(path);

        if (now == REPLACED)
            make_file(other);

        EnterSynchronizationBarrier(&start, 0);
        EnterSynchronizationBarrier(&opened, 0);
        EnterSynchronizationBarrier(&closed, 0);

        if (now == REPLACED)
            DeleteFileW(path);

        if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES)
            fail("deleted: %s: it's still there", way_names[now]);
    }

    printf("closed at once, %s: %u times\n", way_names[now], rounds);
    check_space(before, rounds);
}

void check_deleted(DWORD milliseconds) {
    HANDLE threads[MAX_THREADS];

    make_path(path, L"deleted.tmp");
    make_path(other, L"other.tmp");
    InitializeSynchronizationBarrier(&start, thread_count + 1, -1);
    InitializeSynchronizationBarrier(&opened, thread_count + 1, -1);
    InitializeSynchronizationBarrier(&closed, thread_count + 1, -1);

    done = false;

    for (int i = 0; i < thread_count; i++)
        threads[i] = CreateThread(NULL, 0, close_together, (void*)(uintptr_t)i, 0, NULL);

    for (now = 0; now < WAYS; now++)
        delete_for(milliseconds / WAYS);

    done = true;

    EnterSynchronizationBarrier(&start, 0);
    WaitForMultipleObjects(thread_count, threads, TRUE, INFINITE);
}
