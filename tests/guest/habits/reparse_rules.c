// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Requests for reparse points with something wrong in them: each has its own answer.

#include "habits.h"

#define OWN_TAG 0x00001234 // (nobody's: a tag that isn't Microsoft's has a GUID)
#define MS_TAG 0x80001234
#define MAX_DATA 16384

NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);

typedef struct {
    const wchar_t* name;
    DWORD code, tag, length; // the length that is in the data
    DWORD in, out;           // the sizes of the buffers; there's none for 0
    NTSTATUS want;
} wrong_request;

static const DWORD set = FSCTL_SET_REPARSE_POINT, get = FSCTL_GET_REPARSE_POINT, del = FSCTL_DELETE_REPARSE_POINT;

static NTSTATUS send(const wrong_request* r) {
    static BYTE in[MAX_DATA + 64], out[MAX_DATA + 64];
    HANDLE h = open_file(r->name, r->code == get ? FILE_READ_ATTRIBUTES : GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                         FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS);
    IO_STATUS_BLOCK iosb;
    NTSTATUS status;

    memset(in, 0x11, sizeof(in));
    memcpy(in, &r->tag, 4);
    memcpy(in + 4, &r->length, 4);

    status = NtFsControlFile(h, NULL, NULL, NULL, &iosb, r->code, r->in ? in : NULL, r->in, r->out ? out : NULL, r->out);

    CloseHandle(h);

    return status;
}

static void set_attribute(const wchar_t* name) {
    BYTE list[32] = { 0 };
    HANDLE h = open_file(name, FILE_WRITE_EA, SHARE_ALL, OPEN_EXISTING, 0);
    IO_STATUS_BLOCK iosb;

    list[5] = 4; // the lengths of its name and value
    list[6] = 1;
    memcpy(list + 8, "NAME\0v", 6);

    if (NtSetEaFile(h, &iosb, list, 14) < 0)
        report("setting an extended attribute");

    CloseHandle(h);
}

void check_wrong_reparse_requests(void) {
    static const wrong_request requests[] = {
        { L"plain", set, OWN_TAG, 8, 32, 8, 0 },
        { L"plain", set, OWN_TAG, 8, 0, 0, 0 },
        { L"plain", set, OWN_TAG, 0, 4, 0, 0 },
        { L"plain", set, OWN_TAG, 0, 8, 0, 0 },
        { L"plain", set, OWN_TAG, 8, 31, 0, 0 },
        { L"plain", set, OWN_TAG, 8, 16, 0, 0 },
        { L"plain", set, MS_TAG, 8, 32, 0, 0 },
        { L"plain", set, MS_TAG, 8, 15, 0, 0 },
        { L"plain", set, OWN_TAG, MAX_DATA - 23, MAX_DATA + 1, 0, 0 },
        { L"plain", set, 0, 8, 16, 0, 0 },
        { L"plain", set, 1, 8, 16, 0, 0 },
        { L"plain", set, 0, 8, 32, 0, 0 },
        { L"plain", set, 1, 8, 32, 0, 0 },
        { L"plain", set, 2, 8, 16, 0, 0 },
        { L"plain", set, 0, 9, 16, 0, 0 },
        { L"plain", set, IO_REPARSE_TAG_MOUNT_POINT, 8, 16, 0, 0 },
        { L"plain", set, IO_REPARSE_TAG_MOUNT_POINT, 0, 8, 0, 0 },
        { L"plain:stream", set, IO_REPARSE_TAG_MOUNT_POINT, 8, 16, 0, 0 },
        { L"folder", set, IO_REPARSE_TAG_MOUNT_POINT, 8, 16, 0, 0 },
        { L"folder", set, IO_REPARSE_TAG_MOUNT_POINT, 0, 8, 0, 0 },
        { L"plain", set, IO_REPARSE_TAG_SYMLINK, 8, 16, 0, 0 },
        { L"with EAs", set, OWN_TAG, 8, 32, 0, 0 },
        { L"plain", del, OWN_TAG, 0, 24, 8, 0 },
        { L"plain", del, OWN_TAG, 0, 0, 0, 0 },
        { L"plain", del, OWN_TAG, 0, 4, 0, 0 },
        { L"plain", del, OWN_TAG, 0, 8, 0, 0 },
        { L"plain", del, OWN_TAG, 0, 24, 0, 0 },
        { L"plain", del, OWN_TAG, 0, 25, 0, 0 },
        { L"plain", del, OWN_TAG, 1, 24, 0, 0 },
        { L"plain", del, 0, 0, 8, 0, 0 },
        { L"plain", del, 1, 0, 8, 0, 0 },
        { L"plain", get, 0, 0, 0, 0, 0 },
        { L"plain", get, 0, 0, 0, 4, 0 },
        { L"plain", get, 0, 0, 0, 1024, 0 },
        { L"plain", get, 0, 0, 8, 1024, 0 },
        { L"own", set, OWN_TAG + 1, 8, 32, 0, 0 },
        { L"own", set, OWN_TAG, 8, 32, 8, 0 },
        { L"own", del, OWN_TAG, 0, 24, 8, 0 },
        { L"own", del, OWN_TAG, 0, 0, 0, 0 },
        { L"own", del, OWN_TAG, 0, 4, 0, 0 },
        { L"own", del, OWN_TAG, 0, 8, 0, 0 },
        { L"own", del, OWN_TAG, 0, 25, 0, 0 },
        { L"own", del, OWN_TAG, 8, 32, 0, 0 },
        { L"own", del, OWN_TAG, 1, 24, 0, 0 },
        { L"own", del, OWN_TAG + 1, 0, 24, 0, 0 },
        { L"own", del, MS_TAG, 0, 8, 0, 0 },
        { L"own", del, 0, 0, 8, 0, 0 },
        { L"own", del, 1, 0, 24, 0, 0 },
        { L"own", get, 0, 0, 0, 0, 0 },
        { L"own", get, 0, 0, 0, 4, 0 },
        { L"own", get, 0, 0, 0, 8, 0 },
        { L"own", get, 0, 0, 0, 23, 0 },
        { L"own", get, 0, 0, 0, 24, 0 },
        { L"own", get, 0, 0, 0, 31, 0 },
        { L"own", get, 0, 0, 8, 1024, 0 },
    };
    const wrong_request make = { L"own", set, OWN_TAG, 8, 32, 0, 0 };

    make_file(L"plain", "");
    make_file(L"plain:stream", "x");
    make_file(L"with EAs", "");
    make_file(L"own", "");
    CreateDirectoryW(get_path(L"folder"), NULL);
    set_attribute(L"with EAs");

    if (send(&make))
        report("making a reparse point: %lx", send(&make));

    for (size_t i = 0; i < ARRAYSIZE(requests); i++) {
        const wrong_request* r = &requests[i];
        NTSTATUS got = send(r);

        if (got != r->want)
            report("%d: %s %ls, tag %lx, length %lu, buffers of %lu and %lu bytes: %lx instead of %lx", (int)i,
                   r->code == set ? "setting" : r->code == get ? "reading" : "deleting", r->name, r->tag, r->length, r->in, r->out,
                   got, r->want);
    }
}
