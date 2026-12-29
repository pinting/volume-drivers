// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Requests that open, create and delete files and directories.

#include "pool.h"
#include <wchar.h>

#define INFO_DISPOSITION_EX 21

void open_close(int i) {
    close(open_rw(L"a"));
}

// If a volume can't be mounted, Windows tries to mount it again each time you open something on it
// (test B30).
void open_root(int i) {
    wchar_t root[8];

    _snwprintf(root, 8, L"%lc:\\", dir[0]);
    close(CreateFileW(root, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL));
}

void open_missing(int i) {
    close(open_file(L"missing", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
}

void open_missing_folder(int i) {
    close(open_file(L"missing\\x", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
}

void open_below_file(int i) {
    close(open_file(L"a\\x", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
}

void open_bad_name(int i) {
    close(open_file(L"b*d?", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0));
}

void open_long_name(int i) {
    wchar_t n[262] = { 0 };

    wmemset(n, L'x', 256);
    close(CreateFileW(get_path(n), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL));
}

void create_existing(int i) {
    close(open_file(L"a", GENERIC_WRITE, SHARE_ALL, CREATE_NEW, 0));
}

void create_folder_existing(int i) {
    CreateDirectoryW(get_path(L"folder"), NULL);
}

void open_folder_as_file(int i) {
    close(open_file(L"folder", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
}

void open_hidden_wrongly(int i) {
    close(open_file(L"hidden", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0));
}

void open_readonly(int i) {
    close(open_file(L"readonly", GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0));
}

void violate_sharing(int i) {
    HANDLE h = open_file(L"a", GENERIC_READ, 0, OPEN_EXISTING, 0);

    close(open_file(L"a", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
    close(h);
}

void overwrite(int i) {
    close(open_file(L"over", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0));
}

void create_delete(int i) {
    close(open_file(L"new", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0));
    DeleteFileW(get_path(L"new"));
}

void delete_on_close(int i) {
    close(open_file(L"new", GENERIC_WRITE | DELETE, SHARE_ALL, CREATE_ALWAYS, FILE_FLAG_DELETE_ON_CLOSE));
}

void delete_posix(int i) {
    HANDLE h = open_rw(L"gone"), h2 = open_rw(L"gone");
    DWORD flags = 3;

    SetFileInformationByHandle(h, (FILE_INFO_BY_HANDLE_CLASS)INFO_DISPOSITION_EX, &flags, sizeof(flags));
    close(h);
    close(h2);
}

void create_folder(int i) {
    CreateDirectoryW(get_path(L"new folder"), NULL);
    RemoveDirectoryW(get_path(L"new folder"));
}

void delete_full_folder(int i) {
    RemoveDirectoryW(get_path(L"folder"));
}

void open_by_id(int i) {
    HANDLE v = CreateFileW(dir, 0, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL), h = open_rw(L"a");
    BY_HANDLE_FILE_INFORMATION b;
    FILE_ID_DESCRIPTOR id = { .dwSize = sizeof(id), .Type = FileIdType };

    if (GetFileInformationByHandle(h, &b)) {
        id.FileId.LowPart = b.nFileIndexLow;
        id.FileId.HighPart = (LONG)b.nFileIndexHigh;

        close(OpenFileById(v, &id, GENERIC_READ, SHARE_ALL, NULL, 0));

        id.FileId.LowPart += 100000; // this doesn't exist

        close(OpenFileById(v, &id, GENERIC_READ, SHARE_ALL, NULL, 0));
    }

    close(h);
    close(v);
}

void use_symlink(int i) {
    CreateSymbolicLinkW(get_path(L"link"), L"a", 0);
    close(open_file(L"link", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
    DeleteFileW(get_path(L"link"));
}

void open_through_link(int i) {
    close(open_file(L"to folder\\in folder", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0));
}
