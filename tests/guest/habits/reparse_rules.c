// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Invalid requests for reparse points, each of which has its own error.

#include "habits.h"

#define OWN_TAG 0x00001234 // unused tag; those that don't belong to Microsoft need a GUID
#define MS_TAG 0x80001234
#define MAX_DATA 16384
#define JUNCTION 26 // length of the data written by write_junction

#define BAD_SIZE ((NTSTATUS)0xC0000206) // STATUS_INVALID_BUFFER_SIZE
#define BAD_BUFFER ((NTSTATUS)0xC00000E8) // STATUS_INVALID_USER_BUFFER
#define BAD_DATA ((NTSTATUS)0xC0000278) // STATUS_IO_REPARSE_DATA_INVALID
#define BAD_TAG ((NTSTATUS)0xC0000276) // STATUS_IO_REPARSE_TAG_INVALID
#define OTHER_TAG ((NTSTATUS)0xC0000277) // STATUS_IO_REPARSE_TAG_MISMATCH
#define NOT_REPARSE ((NTSTATUS)0xC0000275) // STATUS_NOT_A_REPARSE_POINT
#define NOT_FOLDER ((NTSTATUS)0xC0000103) // STATUS_NOT_A_DIRECTORY
#define TOO_SMALL ((NTSTATUS)0xC0000023) // STATUS_BUFFER_TOO_SMALL
#define CUT_OFF ((NTSTATUS)0x80000005) // STATUS_BUFFER_OVERFLOW

NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);

typedef struct {
    const wchar_t* name;
    DWORD code, tag, length; // the length given in the data
    DWORD in, out;           // sizes of the buffers, with 0 meaning that there isn't one
    NTSTATUS want;
    DWORD bytes; // number of bytes returned
} wrong_request;

static const DWORD set = FSCTL_SET_REPARSE_POINT, get = FSCTL_GET_REPARSE_POINT, del = FSCTL_DELETE_REPARSE_POINT;

// Writes the data for a junction to C:, for requests where the contents are valid.
static void write_junction(BYTE* data) {
    const WORD lengths[4] = { 0, 14, 16, 0 }; // offsets and lengths of the path and of the name to display

    memcpy(data, lengths, sizeof(lengths));
    memcpy(data + sizeof(lengths), L"\\??\\C:\\\0", 18);
}

static NTSTATUS send(const wrong_request* r, DWORD* bytes) {
    static BYTE in[MAX_DATA + 64], out[MAX_DATA + 64];
    HANDLE h = open_file(r->name, r->code == get ? FILE_READ_ATTRIBUTES : GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                         FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS);
    IO_STATUS_BLOCK iosb;
    NTSTATUS status;

    memset(in, 0x11, sizeof(in));
    memcpy(in, &r->tag, 4);
    memcpy(in + 4, &r->length, 4);

    if (r->tag == IO_REPARSE_TAG_MOUNT_POINT && r->length == JUNCTION)
        write_junction(in + 8);

    iosb.Information = 0;

    status = NtFsControlFile(h, NULL, NULL, NULL, &iosb, r->code, r->in ? in : NULL, r->in, r->out ? out : NULL, r->out);

    CloseHandle(h);
    *bytes = (DWORD)iosb.Information;

    return status;
}

static void set_attribute(const wchar_t* name) {
    BYTE list[32] = { 0 };
    HANDLE h = open_file(name, FILE_WRITE_EA, SHARE_ALL, OPEN_EXISTING, 0);
    IO_STATUS_BLOCK iosb;

    list[5] = 4; // lengths of its name and value
    list[6] = 1;
    memcpy(list + 8, "NAME\0v", 6);

    if (NtSetEaFile(h, &iosb, list, 14) < 0)
        report("setting an extended attribute");

    CloseHandle(h);
}

void check_wrong_reparse_requests(void) {
    // these are the errors returned by NTFS in Windows 11
    static const wrong_request requests[] = {
        { L"plain", set, OWN_TAG, 8, 32, 8, STATUS_INVALID_PARAMETER, 0 },
        { L"plain", set, OWN_TAG, 8, 0, 0, BAD_SIZE, 0 },
        { L"plain", set, OWN_TAG, 0, 4, 0, BAD_DATA, 0 },
        { L"plain", set, OWN_TAG, 0, 8, 0, BAD_DATA, 0 },
        { L"plain", set, OWN_TAG, 8, 31, 0, BAD_DATA, 0 },
        { L"plain", set, OWN_TAG, 8, 16, 0, BAD_DATA, 0 },
        { L"plain", set, MS_TAG, 8, 15, 0, BAD_DATA, 0 },
        { L"plain", set, MS_TAG, 8, 17, 0, BAD_DATA, 0 },
        { L"plain", set, IO_REPARSE_TAG_MOUNT_POINT, JUNCTION, 8 + JUNCTION, 0, NOT_FOLDER, 0 },
        { L"plain:stream", set, IO_REPARSE_TAG_MOUNT_POINT, JUNCTION, 8 + JUNCTION, 0, NOT_FOLDER, 0 },
        { L"plain", set, IO_REPARSE_TAG_MOUNT_POINT, JUNCTION, 24 + JUNCTION, 0, BAD_DATA, 0 },
        { L"reparse folder", set, IO_REPARSE_TAG_MOUNT_POINT, JUNCTION, 24 + JUNCTION, 0, BAD_DATA, 0 },
        { L"reparse folder", get, 0, 0, 0, 1024, NOT_REPARSE, 0 },
        { L"long", set, MS_TAG, 8, 32, 0, 0, 0 },
        { L"long", get, 0, 0, 0, 4, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 8, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 12, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 15, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 16, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 19, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 20, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 24, TOO_SMALL, 0 },
        { L"long", get, 0, 0, 0, 28, CUT_OFF, 28 },
        { L"long", get, 0, 0, 0, 1024, 0, 32 },
        { L"long", set, MS_TAG, 8, 16, 0, 0, 0 },
        { L"long", get, 0, 0, 0, 1024, 0, 16 },
        { L"long", del, MS_TAG, 0, 24, 0, 0, 0 },
        { L"short", set, MS_TAG, 8, 16, 0, 0, 0 },
        { L"short", get, 0, 0, 0, 1024, 0, 16 },
        { L"short", get, 0, 0, 0, 7, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 8, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 11, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 12, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 15, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 16, 0, 16 },
        { L"short", set, MS_TAG, 64, 72, 0, 0, 0 },
        { L"short", get, 0, 0, 0, 15, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 16, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 19, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 20, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 23, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 24, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 27, TOO_SMALL, 0 },
        { L"short", get, 0, 0, 0, 28, CUT_OFF, 28 },
        { L"short", get, 0, 0, 0, 71, CUT_OFF, 71 },
        { L"short", set, MS_TAG, 8, 32, 0, 0, 0 },
        { L"short", get, 0, 0, 0, 1024, 0, 32 },
        { L"short", del, MS_TAG, 0, 8, 0, 0, 0 },
        { L"plain", set, OWN_TAG, MAX_DATA - 23, MAX_DATA + 1, 0, BAD_DATA, 0 },
        { L"plain", set, 0, 8, 16, 0, BAD_TAG, 0 },
        { L"plain", set, 1, 8, 16, 0, BAD_TAG, 0 },
        { L"plain", set, 0, 8, 32, 0, BAD_TAG, 0 },
        { L"plain", set, 1, 8, 32, 0, BAD_TAG, 0 },
        { L"plain", set, 2, 8, 16, 0, BAD_TAG, 0 },
        { L"plain", set, 0, 9, 16, 0, BAD_TAG, 0 },
        { L"plain", set, IO_REPARSE_TAG_MOUNT_POINT, 8, 16, 0, BAD_DATA, 0 },
        { L"plain", set, IO_REPARSE_TAG_MOUNT_POINT, 0, 8, 0, BAD_DATA, 0 },
        { L"plain:stream", set, IO_REPARSE_TAG_MOUNT_POINT, 8, 16, 0, BAD_DATA, 0 },
        { L"reparse folder", set, IO_REPARSE_TAG_MOUNT_POINT, 8, 16, 0, BAD_DATA, 0 },
        { L"reparse folder", set, IO_REPARSE_TAG_MOUNT_POINT, 0, 8, 0, BAD_DATA, 0 },
        { L"plain", set, IO_REPARSE_TAG_SYMLINK, 8, 16, 0, BAD_DATA, 0 },
        { L"with EAs", set, OWN_TAG, 8, 32, 0, 0, 0 },
        { L"plain", del, OWN_TAG, 0, 24, 8, STATUS_INVALID_PARAMETER, 0 },
        { L"plain", del, OWN_TAG, 0, 0, 0, BAD_SIZE, 0 },
        { L"plain", del, OWN_TAG, 0, 4, 0, BAD_DATA, 0 },
        { L"plain", del, OWN_TAG, 0, 8, 0, BAD_DATA, 0 },
        { L"plain", del, OWN_TAG, 0, 24, 0, NOT_REPARSE, 0 },
        { L"plain", del, OWN_TAG, 0, 25, 0, BAD_DATA, 0 },
        { L"plain", del, OWN_TAG, 1, 24, 0, BAD_DATA, 0 },
        { L"plain", del, 0, 0, 8, 0, BAD_TAG, 0 },
        { L"plain", del, 1, 0, 8, 0, BAD_TAG, 0 },
        { L"plain", get, 0, 0, 0, 0, BAD_BUFFER, 0 },
        { L"plain", get, 0, 0, 0, 4, NOT_REPARSE, 0 },
        { L"plain", get, 0, 0, 0, 1024, NOT_REPARSE, 0 },
        { L"plain", get, 0, 0, 8, 1024, STATUS_INVALID_PARAMETER, 0 },
        { L"own", set, OWN_TAG + 1, 8, 32, 0, OTHER_TAG, 0 },
        { L"own", set, OWN_TAG, 8, 32, 8, STATUS_INVALID_PARAMETER, 0 },
        { L"own", del, OWN_TAG, 0, 24, 8, STATUS_INVALID_PARAMETER, 0 },
        { L"own", del, OWN_TAG, 0, 0, 0, BAD_SIZE, 0 },
        { L"own", del, OWN_TAG, 0, 4, 0, BAD_DATA, 0 },
        { L"own", del, OWN_TAG, 0, 8, 0, BAD_DATA, 0 },
        { L"own", del, OWN_TAG, 0, 25, 0, BAD_DATA, 0 },
        { L"own", del, OWN_TAG, 8, 32, 0, BAD_DATA, 0 },
        { L"own", del, OWN_TAG, 1, 24, 0, BAD_DATA, 0 },
        { L"own", del, OWN_TAG + 1, 0, 24, 0, OTHER_TAG, 0 },
        { L"own", del, MS_TAG, 0, 8, 0, OTHER_TAG, 0 },
        { L"own", del, 0, 0, 8, 0, BAD_TAG, 0 },
        { L"own", del, 1, 0, 24, 0, BAD_TAG, 0 },
        { L"own", get, 0, 0, 0, 0, BAD_BUFFER, 0 },
        { L"own", get, 0, 0, 0, 4, TOO_SMALL, 0 },
        { L"own", get, 0, 0, 0, 8, TOO_SMALL, 0 },
        { L"own", get, 0, 0, 0, 23, TOO_SMALL, 0 },
        { L"own", get, 0, 0, 0, 24, TOO_SMALL, 0 },
        { L"own", get, 0, 0, 0, 25, TOO_SMALL, 0 },
        { L"own", get, 0, 0, 0, 27, TOO_SMALL, 0 },
        { L"own", get, 0, 0, 0, 28, CUT_OFF, 28 },
        { L"own", get, 0, 0, 0, 31, CUT_OFF, 31 },
        { L"own", get, 0, 0, 0, 1024, 0, 32 },
        { L"own", get, 0, 0, 8, 1024, STATUS_INVALID_PARAMETER, 0 },
    };
    const wrong_request make = { L"own", set, OWN_TAG, 8, 32, 0, 0, 0 };

    static const wchar_t* files[] = { L"plain", L"with EAs", L"own", L"long", L"short" };
    NTSTATUS status;
    DWORD bytes;

    for (size_t i = 0; i < ARRAYSIZE(files); i++)
        make_file(files[i], "");

    make_file(L"plain:stream", "x");
    CreateDirectoryW(get_path(L"reparse folder"), NULL);
    set_attribute(L"with EAs");

    status = send(&make, &bytes);

    if (status)
        report("making a reparse point: %lx", status);

    for (size_t i = 0; i < ARRAYSIZE(requests); i++) {
        const wrong_request* r = &requests[i];

        status = send(r, &bytes);

        if (status != r->want || bytes != r->bytes)
            report("%d: %s %ls, tag %lx, length %lu, buffers of %lu and %lu bytes: %lx, %lu instead of %lx, %lu", (int)i,
                   r->code == set ? "setting" : r->code == get ? "reading" : "deleting", r->name, r->tag, r->length, r->in, r->out,
                   status, bytes, r->want, r->bytes);
    }
    for (size_t i = 0; i < ARRAYSIZE(files); i++) {
        if (!DeleteFileW(get_path(files[i])))
            report("deleting %ls: %lu", files[i], GetLastError());
    }

    if (!RemoveDirectoryW(get_path(L"reparse folder")))
        report("removing the folder: %lu", GetLastError());
}
