// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Requests that rename and link files, use their streams, and list directories.

#include "pool.h"

#define INFO_RENAME_EX 22

NTSTATUS NTAPI NtQueryDirectoryFile(HANDLE, HANDLE, PIO_APC_ROUTINE, PVOID, PIO_STATUS_BLOCK, PVOID, ULONG, ULONG,
                                    BOOLEAN, PUNICODE_STRING, BOOLEAN);

void rename_there_and_back(int i) {
    MoveFileW(get_path(L"small"), get_path(L"moved"));
    MoveFileW(get_path(L"moved"), get_path(L"small"));
}

void rename_across(int i) {
    MoveFileW(get_path(L"small"), get_path(L"folder\\moved"));
    MoveFileW(get_path(L"folder\\moved"), get_path(L"small"));
}

void rename_folder(int i) {
    MoveFileW(get_path(L"folder"), get_path(L"folder2"));
    MoveFileW(get_path(L"folder2"), get_path(L"folder"));
}

void rename_onto(int i) {
    MoveFileW(get_path(L"small"), get_path(L"a"));
}

void rename_below_itself(int i) {
    MoveFileW(get_path(L"folder"), get_path(L"folder\\x"));
}

void rename_replacing(int i) {
    close(open_rw(L"source"));
    MoveFileExW(get_path(L"source"), get_path(L"over"), MOVEFILE_REPLACE_EXISTING);
}

void replace_file(int i) {
    close(open_rw(L"source"));
    ReplaceFileW(get_path(L"over"), get_path(L"source"), get_path(L"backup"), 0, NULL, NULL);
}

void rename_posix(int i) {
    HANDLE h = open_rw(L"source"), t = open_rw(L"over");
    struct {
        DWORD Flags;
        HANDLE Root;
        DWORD Length;
        WCHAR Name[MAX_PATH];
    } r = { .Flags = 3 };

    wcscpy(r.Name, get_path(L"over"));

    r.Length = (DWORD)(wcslen(r.Name) * 2);

    SetFileInformationByHandle(h, (FILE_INFO_BY_HANDLE_CLASS)INFO_RENAME_EX, &r, sizeof(r));
    close(t);
    close(h);
}

void link_unlink(int i) {
    CreateHardLinkW(get_path(L"another name"), get_path(L"a"), NULL);
    DeleteFileW(get_path(L"another name"));
}

void link_existing(int i) {
    CreateHardLinkW(get_path(L"small"), get_path(L"a"), NULL);
}

void list_link_names(int i) {
    wchar_t n[MAX_PATH];
    DWORD len = MAX_PATH;
    HANDLE f = FindFirstFileNameW(get_path(L"a"), 0, &len, n);

    if (f != INVALID_HANDLE_VALUE)
        FindClose(f);
}

void write_stream(int i) {
    HANDLE h = open_rw(L"a:stream");
    DWORD n;

    WriteFile(h, buf, 50, &n, NULL);
    close(h);
}

void delete_stream(int i) {
    close(open_rw(L"a:gone"));
    DeleteFileW(get_path(L"a:gone"));
}

void open_missing_stream(int i) {
    close(open_file(L"a:missing", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
}

void list_streams(int i) {
    WIN32_FIND_STREAM_DATA d;
    HANDLE f = FindFirstStreamW(get_path(L"a"), FindStreamInfoStandard, &d, 0);

    if (f != INVALID_HANDLE_VALUE) {
        while (FindNextStreamW(f, &d))
            ;

        FindClose(f);
    }
}

static void list(const wchar_t* pattern) {
    WIN32_FIND_DATAW d;
    HANDLE f = FindFirstFileW(get_path(pattern), &d);

    if (f != INVALID_HANDLE_VALUE) {
        while (FindNextFileW(f, &d))
            ;

        FindClose(f);
    }
}

void list_all(int i) {
    list(L"*");
}

void list_some(int i) {
    list(L"s*l?");
}

void list_none(int i) {
    list(L"no such*");
}

void list_classes(int i) {
    static const ULONG classes[] = { 1, 2, 3, 12, 37, 38, 60, 63, 99 };
    HANDLE h = open_file(L"", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    IO_STATUS_BLOCK io;

    for (size_t k = 0; k < ARRAYSIZE(classes); k++)
        NtQueryDirectoryFile(h, NULL, NULL, NULL, &io, buf, k % 2 ? 4096 : 100, classes[k], FALSE, NULL, TRUE);

    close(h);
}
