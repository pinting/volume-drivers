// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Object IDs, by which the shell's links find a file that was moved.

#include "habits.h"

typedef struct {
    BYTE id[16];
    BYTE birth[48]; // the volume, the ID and the domain that it had first
} object_id;

static DWORD request(const wchar_t* name, DWORD access, DWORD code, void* in, DWORD in_len, object_id* out) {
    HANDLE h = open_file(name, access, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    DWORD n, error = DeviceIoControl(h, code, in, in_len, out, out ? sizeof(*out) : 0, &n, NULL) ? 0 : GetLastError();

    CloseHandle(h);

    return error;
}

static void expect(const char* what, DWORD error, DWORD expected) {
    if (error != expected)
        report("%s: error %lu instead of %lu", what, error, expected);
}

void check_object_ids(void) {
    object_id made = { 0 }, again = { 0 }, folder = { 0 }, moved = { 0 };
    BYTE extended[48];

    memset(extended, 7, sizeof(extended));
    make_file(L"known", "x");
    CreateDirectoryW(get_path(L"known folder"), NULL);

    expect("reading none", request(L"known", FILE_READ_ATTRIBUTES, FSCTL_GET_OBJECT_ID, NULL, 0, &made), ERROR_FILE_NOT_FOUND);
    expect("deleting none", request(L"known", FILE_WRITE_ATTRIBUTES, FSCTL_DELETE_OBJECT_ID, NULL, 0, NULL), 0);
    expect("making one", request(L"known", FILE_READ_ATTRIBUTES, FSCTL_CREATE_OR_GET_OBJECT_ID, NULL, 0, &made), 0);
    expect("asking again", request(L"known", FILE_READ_ATTRIBUTES, FSCTL_CREATE_OR_GET_OBJECT_ID, NULL, 0, &again), 0);

    if (memcmp(&made, &again, sizeof(made)))
        report("it has another ID the second time");

    if (memcmp(made.id, made.birth + 16, sizeof(made.id)))
        report("a new ID isn't the first that the file has");

    expect("a folder's", request(L"known folder", FILE_READ_ATTRIBUTES, FSCTL_CREATE_OR_GET_OBJECT_ID, NULL, 0, &folder), 0);

    if (!memcmp(folder.id, made.id, sizeof(made.id)))
        report("two files have the same ID");

    if (!MoveFileW(get_path(L"known"), get_path(L"known folder\\moved")))
        report("moving the file: error %lu", GetLastError());

    expect("after a move", request(L"known folder\\moved", FILE_READ_ATTRIBUTES, FSCTL_GET_OBJECT_ID, NULL, 0, &moved), 0);

    if (memcmp(&made, &moved, sizeof(made)))
        report("the moved file has another ID");

    expect("changing the rest", request(L"known folder\\moved", FILE_WRITE_ATTRIBUTES, FSCTL_SET_OBJECT_ID_EXTENDED, extended,
                                        sizeof(extended), NULL), 0);
    expect("reading that", request(L"known folder\\moved", FILE_READ_ATTRIBUTES, FSCTL_GET_OBJECT_ID, NULL, 0, &moved), 0);

    if (memcmp(moved.id, made.id, sizeof(made.id)) || memcmp(moved.birth, extended, sizeof(extended)))
        report("the ID isn't what it was changed to");

    expect("deleting it", request(L"known folder\\moved", FILE_WRITE_ATTRIBUTES, FSCTL_DELETE_OBJECT_ID, NULL, 0, NULL), 0);
    expect("reading it then", request(L"known folder\\moved", FILE_READ_ATTRIBUTES, FSCTL_GET_OBJECT_ID, NULL, 0, &moved),
           ERROR_FILE_NOT_FOUND);
}

// A folder can't be renamed while something in it is open.
void check_rename_around_an_open_file(void) {
    HANDLE h;

    CreateDirectoryW(get_path(L"around"), NULL);
    CreateDirectoryW(get_path(L"around\\inner"), NULL);
    make_file(L"around\\inner\\open", "x");

    h = open_file(L"around\\inner\\open", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    if (MoveFileW(get_path(L"around"), get_path(L"around 2")) || GetLastError() != ERROR_ACCESS_DENIED)
        report("with an open file two folders below: error %lu", GetLastError());

    CloseHandle(h);

    h = open_file(L"around\\inner", FILE_LIST_DIRECTORY, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    if (MoveFileW(get_path(L"around"), get_path(L"around 2")) || GetLastError() != ERROR_ACCESS_DENIED)
        report("with an open folder in it: error %lu", GetLastError());

    CloseHandle(h);

    if (!MoveFileW(get_path(L"around"), get_path(L"around 2")))
        report("with nothing open any more: error %lu", GetLastError());
}
