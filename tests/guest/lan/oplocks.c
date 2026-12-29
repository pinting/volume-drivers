// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks oplocks, and other programs that break them.

#include "lan.h"

#ifndef FILE_FLAG_OPEN_REQUIRING_OPLOCK
#define FILE_FLAG_OPEN_REQUIRING_OPLOCK 0x00040000
#endif

#define RH (OPLOCK_LEVEL_CACHE_READ | OPLOCK_LEVEL_CACHE_HANDLE)
#define RWH (RH | OPLOCK_LEVEL_CACHE_WRITE)
#define ROUNDS 60

typedef struct {
    const char* name;
    DWORD code; // FSCTL_REQUEST_OPLOCK, or one of the old types
    DWORD level;
    LPTHREAD_START_ROUTINE other;
} kind;

static __declspec(noreturn) void die(const char* what) {
    printf("FAIL %s: error %lu\n", what, GetLastError());
    exit(1);
}

// What the other programs do. Each of these has to wait for the holder and then succeed.

static DWORD open_and_close(const wchar_t* path, DWORD share, DWORD disposition) {
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, share, NULL, disposition, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return GetLastError();

    CloseHandle(h);

    return 0;
}

static DWORD WINAPI open_exclusively(void* path) {
    return open_and_close(path, 0, OPEN_EXISTING);
}

static DWORD WINAPI open_shared(void* path) {
    return open_and_close(path, SHARE_ALL, OPEN_EXISTING);
}

static DWORD WINAPI replace(void* path) {
    wchar_t new_path[MAX_PATH];
    DWORD error;

    swprintf(new_path, MAX_PATH, L"%ls.new", (wchar_t*)path);

    error = open_and_close(new_path, 0, CREATE_ALWAYS);

    if (error)
        return error;

    return MoveFileExW(new_path, path, MOVEFILE_REPLACE_EXISTING) ? 0 : GetLastError();
}

static DWORD WINAPI delete(void* path) {
    return DeleteFileW(path) ? 0 : GetLastError();
}

static const kind kinds[] = {
    { "RH, opened exclusively", FSCTL_REQUEST_OPLOCK, RH, open_exclusively },
    { "RWH, opened exclusively", FSCTL_REQUEST_OPLOCK, RWH, open_exclusively },
    { "RWH, opened", FSCTL_REQUEST_OPLOCK, RWH, open_shared },
    { "RH, replaced", FSCTL_REQUEST_OPLOCK, RH, replace },
    { "RH, deleted", FSCTL_REQUEST_OPLOCK, RH, delete },
    { "filter, opened exclusively", FSCTL_REQUEST_FILTER_OPLOCK, 0, open_exclusively },
    { "batch, opened", FSCTL_REQUEST_BATCH_OPLOCK, 0, open_shared },
};

// Requests an oplock. ERROR_IO_PENDING means that it was granted, and o completes when it gets
// broken.
static DWORD request_oplock(HANDLE h, DWORD code, DWORD level, REQUEST_OPLOCK_OUTPUT_BUFFER* out, OVERLAPPED* o) {
    REQUEST_OPLOCK_INPUT_BUFFER in = {
        .StructureVersion = REQUEST_OPLOCK_CURRENT_VERSION,
        .StructureLength = sizeof(in),
        .RequestedOplockLevel = level,
        .Flags = REQUEST_OPLOCK_INPUT_FLAG_REQUEST,
    };

    bool is_new = code == FSCTL_REQUEST_OPLOCK;

    *out = (REQUEST_OPLOCK_OUTPUT_BUFFER){
        .StructureVersion = REQUEST_OPLOCK_CURRENT_VERSION,
        .StructureLength = sizeof(*out),
    };

    if (DeviceIoControl(h, code, is_new ? &in : NULL, is_new ? sizeof(in) : 0, is_new ? out : NULL,
                        is_new ? sizeof(*out) : 0, NULL, o))
        return ERROR_SUCCESS;

    return GetLastError();
}

// Has another program break h's oplock, and acknowledges this by closing h.
static void break_oplock(const kind* k, HANDLE h, const OVERLAPPED* o, wchar_t* path, DWORD wait) {
    HANDLE thread = CreateThread(NULL, 0, k->other, path, 0, NULL);
    DWORD error = 0;

    if (WaitForSingleObject(o->hEvent, 5000) != WAIT_OBJECT_0) {
        printf("FAIL %s: not told of the other program\n", k->name);
        exit(1);
    }

    if (WaitForSingleObject(thread, wait) == WAIT_OBJECT_0) {
        GetExitCodeThread(thread, &error);
        printf("FAIL %s: the other program didn't wait (its error %lu)\n", k->name, error);
        exit(1);
    }

    CloseHandle(h);

    if (WaitForSingleObject(thread, 5000) != WAIT_OBJECT_0 || !GetExitCodeThread(thread, &error) || error) {
        printf("FAIL %s: the other program had the error %lu\n", k->name, error);
        exit(1);
    }

    CloseHandle(thread);
}

static void make_file(const wchar_t* path) {
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, 0, NULL);
    DWORD done;

    if (h == INVALID_HANDLE_VALUE || !WriteFile(h, "some text", 9, &done, NULL))
        die("making the file");

    CloseHandle(h);
}

// If with_open is set, the oplock is requested while opening the file.
static void check_kind(const kind* k, wchar_t* path, bool with_open, DWORD wait) {
    OVERLAPPED o = { .hEvent = CreateEventW(NULL, TRUE, FALSE, NULL) };
    DWORD flags = FILE_FLAG_OVERLAPPED | (with_open ? FILE_FLAG_OPEN_REQUIRING_OPLOCK : 0), error;
    REQUEST_OPLOCK_OUTPUT_BUFFER out;
    HANDLE h;

    make_file(path);

    h = CreateFileW(path, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("opening");

    error = request_oplock(h, k->code, k->level, &out, &o);

    if (error == ERROR_SUCCESS) {
        printf("FAIL %s: the oplock was broken at once\n", k->name);
        exit(1);
    }

    if (error == ERROR_INVALID_FUNCTION || error == ERROR_NOT_SUPPORTED) {
        printf("OPLOCKS_NONE %s: error %lu\n", k->name, error);
        exit(1);
    }

    if (error != ERROR_IO_PENDING) {
        printf("FAIL %s: error %lu\n", k->name, error);
        exit(1);
    }

    break_oplock(k, h, &o, path, wait);
    CloseHandle(o.hEvent);
}

// Requests an oplock and releases it again. Returns 0 if it was granted, or the error.
static DWORD try_oplock(HANDLE h, DWORD level) {
    OVERLAPPED o = { .hEvent = CreateEventW(NULL, TRUE, FALSE, NULL) };
    REQUEST_OPLOCK_OUTPUT_BUFFER out;
    DWORD error = request_oplock(h, FSCTL_REQUEST_OPLOCK, level, &out, &o), size;

    if (error == ERROR_IO_PENDING) {
        CancelIoEx(h, &o);
        GetOverlappedResult(h, &o, &size, TRUE);

        error = 0;
    } else if (error == ERROR_SUCCESS)
        error = ERROR_INVALID_DATA; // broken immediately

    CloseHandle(o.hEvent);

    return error;
}

static DWORD try_while_open(HANDLE h, const wchar_t* other_name) {
    HANDLE other = CreateFileW(other_name, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);
    DWORD error;

    if (other == INVALID_HANDLE_VALUE)
        die("opening the file twice");

    error = try_oplock(h, RWH);

    CloseHandle(other);

    return error;
}

static DWORD try_while_mapped(HANDLE h) {
    HANDLE mapping = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 4096, NULL);
    void* view = mapping ? MapViewOfFile(mapping, FILE_MAP_WRITE, 0, 0, 0) : NULL;
    DWORD error;

    if (!view)
        die("mapping the file");

    error = try_oplock(h, RH);

    UnmapViewOfFile(view);
    CloseHandle(mapping);

    return error;
}

static bool is_exfat(HANDLE h) {
    wchar_t name[MAX_PATH];

    if (!GetVolumeInformationByHandleW(h, NULL, 0, NULL, NULL, NULL, name, MAX_PATH))
        die("asking for the file system's name");

    return !_wcsicmp(name, L"exFAT");
}

// Nobody can cache writes to a file that somebody else has open, whichever name it was opened with.
static bool check_not_alone(const wchar_t* path) {
    DWORD alone, by_name, by_link, mapped;
    wchar_t link[MAX_PATH];
    bool links;
    HANDLE h;

    swprintf(link, MAX_PATH, L"%ls.link", path);
    DeleteFileW(link);

    h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, FILE_FLAG_OVERLAPPED, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("creating a file");

    links = !is_exfat(h); // exFAT doesn't support hard links

    if (links && !CreateHardLinkW(link, path, NULL))
        die("making a hard link");

    alone = try_oplock(h, RWH);
    by_name = try_while_open(h, path);
    by_link = try_while_open(h, links ? link : path);
    mapped = try_while_mapped(h);

    CloseHandle(h);
    DeleteFileW(link);
    printf("an oplock for the only handle: %lu; opened twice: %lu; opened by another name: %lu; mapped: %lu\n", alone,
           by_name, by_link, mapped);

    return !alone && by_name && by_link;
}

int run_oplocks(wchar_t* path) {
    // Try this many times. Whether the handle is really gone by the time the other program is told
    // so is a matter of microseconds.
    for (int round = 0; round < ROUNDS; round++) {
        for (size_t i = 0; i < ARRAYSIZE(kinds); i++) {
            DWORD wait = round ? 5 : 200;

            check_kind(&kinds[i], path, false, wait);
            check_kind(&kinds[i], path, true, wait);
        }
    }

    if (!check_not_alone(path))
        return 1;

    printf("OPLOCKS_OK\n");

    return 0;
}
