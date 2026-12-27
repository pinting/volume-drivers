// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "habits.h"

static DWORD WINAPI open_it(void* unused) {
    HANDLE h = open_file(L"held", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    if (h == INVALID_HANDLE_VALUE)
        return GetLastError();

    CloseHandle(h);

    return ERROR_SUCCESS;
}

static DWORD WINAPI replace_it(void* unused) {
    wchar_t with[MAX_PATH];

    wcscpy(with, get_path(L"another"));

    return MoveFileExW(with, get_path(L"held"), MOVEFILE_REPLACE_EXISTING) ? ERROR_SUCCESS : GetLastError();
}

static bool ask(HANDLE h, DWORD code, void* in, DWORD in_len, void* out, DWORD out_len, OVERLAPPED* ov) {
    memset(ov, 0, sizeof(*ov));
    ov->hEvent = CreateEventW(NULL, TRUE, FALSE, NULL);

    return !DeviceIoControl(h, code, in, in_len, out, out_len, NULL, ov) && GetLastError() == ERROR_IO_PENDING;
}

// Whoever waits for the holder of an oplock finds another one granted when it wakes up. Windows forgets its own lock on
// the way there (bugcheck 0x162), unless the file system does the waiting. Whoever waits gets no processor before both
// have happened, as the holder's thread is on the same one and goes first.
static void check_next_oplock(DWORD first, LPTHREAD_START_ROUTINE by, const char* what) {
    REQUEST_OPLOCK_INPUT_BUFFER in = {
        .StructureVersion = REQUEST_OPLOCK_CURRENT_VERSION,
        .StructureLength = sizeof(in),
        .RequestedOplockLevel = OPLOCK_LEVEL_CACHE_READ | OPLOCK_LEVEL_CACHE_WRITE | OPLOCK_LEVEL_CACHE_HANDLE,
        .Flags = REQUEST_OPLOCK_INPUT_FLAG_REQUEST,
    };
    REQUEST_OPLOCK_OUTPUT_BUFFER out;
    OVERLAPPED old, answer, next;
    HANDLE h, thread;
    DWORD error;

    make_file(L"held", "text");
    make_file(L"another", "text");
    h = CreateFileW(get_path(L"held"), GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_OVERLAPPED, NULL);

    if (!ask(h, first, NULL, 0, NULL, 0, &old)) {
        report("%s: not granted: error %lu", what, GetLastError());
        CloseHandle(h);
        return;
    }

    thread = CreateThread(NULL, 0, by, NULL, CREATE_SUSPENDED, NULL);
    SetThreadAffinityMask(thread, 1);
    SetThreadPriority(thread, THREAD_PRIORITY_IDLE);
    ResumeThread(thread);

    if (WaitForSingleObject(old.hEvent, 5000) != WAIT_OBJECT_0)
        report("%s: the holder isn't told", what);

    Sleep(200); // (until it waits)

    ask(h, FSCTL_OPLOCK_BREAK_ACK_NO_2, NULL, 0, NULL, 0, &answer);

    if (!ask(h, FSCTL_REQUEST_OPLOCK, &in, sizeof(in), &out, sizeof(out), &next))
        report("%s: the next one isn't granted: error %lu", what, GetLastError());
    else if (WaitForSingleObject(next.hEvent, 5000) != WAIT_OBJECT_0)
        report("%s: the holder of the next one isn't told", what);

    CloseHandle(h);

    if (WaitForSingleObject(thread, 10000) != WAIT_OBJECT_0)
        report("%s: it doesn't end", what);
    else if (GetExitCodeThread(thread, &error) && error != ERROR_SUCCESS)
        report("%s: error %lu", what, error);

    CloseHandle(thread);
    CloseHandle(old.hEvent);
    CloseHandle(answer.hEvent);
    CloseHandle(next.hEvent);
    DeleteFileW(get_path(L"held"));
    DeleteFileW(get_path(L"another"));
}

void check_oplock_after_oplock(void) {
    DWORD_PTR all = SetThreadAffinityMask(GetCurrentThread(), 1);

    SetThreadPriority(GetCurrentThread(), THREAD_PRIORITY_HIGHEST);
    check_next_oplock(FSCTL_REQUEST_BATCH_OPLOCK, open_it, "batch");
    check_next_oplock(FSCTL_REQUEST_OPLOCK_LEVEL_1, open_it, "level 1");
    check_next_oplock(FSCTL_REQUEST_FILTER_OPLOCK, open_it, "filter");
    check_next_oplock(FSCTL_REQUEST_BATCH_OPLOCK, replace_it, "batch, replaced");
    check_next_oplock(FSCTL_REQUEST_FILTER_OPLOCK, replace_it, "filter, replaced");
    SetThreadPriority(GetCurrentThread(), THREAD_PRIORITY_NORMAL);
    SetThreadAffinityMask(GetCurrentThread(), all);
}
