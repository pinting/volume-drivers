// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Threads that randomly open, create, truncate, replace and delete the same name.

#include "race.h"

#define ERRORS 2000

typedef enum { OPEN_IT, EMPTY_IT, REPLACE_IT, DELETE_IT, ACTION_COUNT } action;

static const char* const action_names[] = { "opened or created", "created or emptied", "replaced", "deleted" };

static volatile LONG outcomes[ACTION_COUNT][ERRORS]; // how often each error was returned
static wchar_t path[MAX_PATH];

static DWORD write_file(const wchar_t* name, DWORD disposition) {
    HANDLE h = CreateFileW(name, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, disposition, 0, NULL);
    DWORD error = 0, size;

    if (h == INVALID_HANDLE_VALUE)
        return GetLastError();

    if (!WriteFile(h, "race", 4, &size, NULL))
        error = GetLastError();

    CloseHandle(h);

    return error;
}

// Performs an action and returns the error. own is the name of the thread's own file.
static DWORD act(action what, const wchar_t* own) {
    DWORD error;

    switch (what) {
        case OPEN_IT:
            return write_file(path, OPEN_ALWAYS);
        case EMPTY_IT:
            return write_file(path, CREATE_ALWAYS);
        case REPLACE_IT:
            error = write_file(own, CREATE_ALWAYS);

            if (error)
                return error;

            return MoveFileExW(own, path, MOVEFILE_REPLACE_EXISTING) ? 0 : GetLastError();
        default:
            return DeleteFileW(path) ? 0 : GetLastError();
    }
}

static DWORD WINAPI run_churn(void* number) {
    uint32_t random = 12345 + 977 * (uint32_t)(uintptr_t)number;
    wchar_t own[MAX_PATH];

    swprintf(own, MAX_PATH, L"%ls.%d", path, (int)(uintptr_t)number);

    while (!done) {
        action what;
        DWORD error;

        random = random * 1103515245u + 12345u;
        what = (action)((random >> 16) % ACTION_COUNT);
        error = act(what, own);

        InterlockedIncrement(&outcomes[what][min(error, ERRORS - 1)]);
    }

    DeleteFileW(own);

    return 0;
}

// The only errors allowed are those for a file that's about to be deleted.
static bool is_allowed(action what, DWORD error) {
    if (what == DELETE_IT && error == ERROR_FILE_NOT_FOUND)
        return true;

    return !error || error == ERROR_ACCESS_DENIED || error == ERROR_SHARING_VIOLATION;
}

static void check_outcomes(action what) {
    printf("all at once, %s: %ld times", action_names[what], outcomes[what][0]);

    for (DWORD error = 1; error < ERRORS; error++)
        if (outcomes[what][error])
            printf(", error %lu %ld times", error, outcomes[what][error]);

    printf("\n");

    for (DWORD error = 1; error < ERRORS; error++)
        if (outcomes[what][error] && !is_allowed(what, error))
            fail("all at once, %s: error %lu", action_names[what], error);
}

void churn(DWORD milliseconds) {
    make_path(path, L"all.tmp");
    run_threads(run_churn, milliseconds);

    for (int i = 0; i < ACTION_COUNT; i++)
        check_outcomes((action)i);

    DeleteFileW(path);

    if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES)
        fail("all at once: the file is still there after it was deleted");
}
