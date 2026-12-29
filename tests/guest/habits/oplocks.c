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

// A thread is waiting for the holder of an oplock, and when it wakes up another oplock has already
// been granted. Windows then loses track of its own lock (bugcheck 0x162), unless the filesystem
// does the waiting. Both threads run on the same CPU and the holder's has a higher priority, so the
// waiting thread doesn't get to run until both things have happened.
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

    Sleep(200); // wait until it's blocked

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

// Opens a file for writing without waiting for the holder of its oplock to acknowledge the break.
static HANDLE open_without_waiting(const wchar_t* name) {
    HANDLE h = INVALID_HANDLE_VALUE;
    OBJECT_ATTRIBUTES attributes;
    wchar_t path[MAX_PATH + 8];
    IO_STATUS_BLOCK iosb;
    UNICODE_STRING us;
    NTSTATUS status;

    swprintf(path, ARRAYSIZE(path), L"\\??\\%ls", get_path(name));
    RtlInitUnicodeString(&us, path);
    InitializeObjectAttributes(&attributes, &us, OBJ_CASE_INSENSITIVE, NULL, NULL);

    status = NtCreateFile(&h, FILE_WRITE_DATA | SYNCHRONIZE, &attributes, &iosb, NULL, 0, SHARE_ALL, FILE_OPEN,
                          FILE_COMPLETE_IF_OPLOCKED | FILE_NON_DIRECTORY_FILE, NULL, 0);

    if (status < 0) {
        report("opening without waiting: %08lx", (unsigned long)status);

        return INVALID_HANDLE_VALUE;
    }

    return h;
}

static DWORD WINAPI write_to_it(void* h) {
    OVERLAPPED ov = { .hEvent = CreateEventW(NULL, TRUE, FALSE, NULL) };
    DWORD n, error = ERROR_SUCCESS;

    if ((!WriteFile(h, "late", 4, NULL, &ov) && GetLastError() != ERROR_IO_PENDING) || !GetOverlappedResult(h, &ov, &n, TRUE))
        error = GetLastError();

    CloseHandle(ov.hEvent);

    return error;
}

// A program gets killed while its write is waiting for the holder of an oplock. The holder might
// still have changes of its own, so the write mustn't happen until this has been acknowledged. We
// can't use CancelIoEx to test this. Windows' filter manager prevents its APC from reaching a
// thread that's waiting in a driver, so it only returns after the holder has acknowledged the
// break. NTFS doesn't wait in the thread.
void check_killed_while_waiting(void) {
    HANDLE holder, writer, thread;
    OVERLAPPED held;

    make_file(L"held", "text");
    holder = CreateFileW(get_path(L"held"), GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_OVERLAPPED, NULL);

    if (!ask(holder, FSCTL_REQUEST_BATCH_OPLOCK, NULL, 0, NULL, 0, &held))
        report("not granted: error %lu", GetLastError());

    writer = open_without_waiting(L"held");
    thread = CreateThread(NULL, 0, write_to_it, writer, 0, NULL);

    if (WaitForSingleObject(thread, 500) != WAIT_TIMEOUT)
        report("the write doesn't wait for the holder");

    TerminateThread(thread, 0);

    if (WaitForSingleObject(thread, 5000) != WAIT_OBJECT_0)
        report("who writes can't be killed");

    CloseHandle(holder);
    WaitForSingleObject(thread, INFINITE);
    CloseHandle(thread);
    CloseHandle(writer);
    CloseHandle(held.hEvent);

    if (!has_content(L"held", "text"))
        report("what it wrote is in the file");

    DeleteFileW(get_path(L"held"));
}

static DWORD WINAPI open_unreported(void* unused) {
    HANDLE h = CreateFileW(get_path(L"held"), GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return GetLastError();

    CloseHandle(h);

    return ERROR_SUCCESS;
}

// If you cancel an open that's waiting, you don't have to wait for the holder either.
void check_open_cancelled_while_waiting(void) {
    DWORD error = ERROR_SUCCESS;
    HANDLE holder, thread;
    OVERLAPPED held;

    make_file(L"held", "text");
    holder = CreateFileW(get_path(L"held"), GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_OVERLAPPED, NULL);

    if (!ask(holder, FSCTL_REQUEST_BATCH_OPLOCK, NULL, 0, NULL, 0, &held))
        report("not granted: error %lu", GetLastError());

    thread = CreateThread(NULL, 0, open_unreported, NULL, 0, NULL);

    if (WaitForSingleObject(thread, 500) != WAIT_TIMEOUT)
        report("the open doesn't wait for the holder");

    if (!CancelSynchronousIo(thread))
        report("CancelSynchronousIo: error %lu", GetLastError());

    if (WaitForSingleObject(thread, 5000) != WAIT_OBJECT_0)
        report("the open can't be cancelled");

    CloseHandle(holder);
    WaitForSingleObject(thread, INFINITE);
    GetExitCodeThread(thread, &error);

    if (error != ERROR_OPERATION_ABORTED)
        report("the cancelled open: error %lu", error);

    CloseHandle(thread);
    CloseHandle(held.hEvent);
    DeleteFileW(get_path(L"held"));
}
