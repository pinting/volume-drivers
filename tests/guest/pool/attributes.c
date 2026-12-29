// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Requests that query and set information about files.

#include "pool.h"
#include <aclapi.h>

#define REPARSE_HEADER 8

NTSTATUS NTAPI NtSetEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG);
NTSTATUS NTAPI NtQueryEaFile(HANDLE, PIO_STATUS_BLOCK, PVOID, ULONG, BOOLEAN, PVOID, ULONG, PULONG, BOOLEAN);

void query_all(int i) {
    HANDLE h = open_rw(L"a");
    IO_STATUS_BLOCK io;

    for (ULONG c = 1; c < 80; c++)
        NtQueryInformationFile(h, &io, buf, c % 2 ? 4096 : 24, (FILE_INFORMATION_CLASS)c);

    close(h);
}

void query_folder(int i) {
    HANDLE h = open_file(L"folder", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    IO_STATUS_BLOCK io;

    for (ULONG c = 1; c < 80; c++)
        NtQueryInformationFile(h, &io, buf, 4096, (FILE_INFORMATION_CLASS)c);

    close(h);
}

void query_volume(int i) {
    HANDLE h = open_rw(L"a");
    IO_STATUS_BLOCK io;

    for (ULONG c = 1; c < 16; c++)
        NtQueryVolumeInformationFile(h, &io, buf, 512, (FS_INFORMATION_CLASS)c);

    close(h);
}

// These requests fail because the buffer is too small.
void set_wrongly(int i) {
    HANDLE h = open_rw(L"a");
    IO_STATUS_BLOCK io;

    memset(buf, 0, 16);

    // except for 13 and 64, which would delete the file
    for (ULONG c = 1; c < 80; c++)
        if (c != 13 && c != 64)
            NtSetInformationFile(h, &io, buf, 2, (FILE_INFORMATION_CLASS)c);

    close(h);
}

void set_times(int i) {
    HANDLE h = open_rw(L"a");
    FILE_BASIC_INFO b;

    GetFileInformationByHandleEx(h, FileBasicInfo, &b, sizeof(b));

    b.LastWriteTime.QuadPart += 10000000;

    SetFileInformationByHandle(h, FileBasicInfo, &b, sizeof(b));
    close(h);
}

void set_attributes(int i) {
    SetFileAttributesW(get_path(L"small"), i % 2 ? FILE_ATTRIBUTE_HIDDEN : FILE_ATTRIBUTE_NORMAL);
}

void set_security(int i) {
    PSECURITY_DESCRIPTOR sd = NULL;
    PACL dacl = NULL;
    wchar_t* path = (wchar_t*)get_path(L"small");
    SECURITY_INFORMATION protection = i % 2 ? PROTECTED_DACL_SECURITY_INFORMATION
                                            : UNPROTECTED_DACL_SECURITY_INFORMATION;

    if (!GetNamedSecurityInfoW(path, SE_FILE_OBJECT, DACL_SECURITY_INFORMATION, NULL, NULL, &dacl, NULL, &sd))
        SetNamedSecurityInfoW(path, SE_FILE_OBJECT, DACL_SECURITY_INFORMATION | protection, NULL, NULL, dacl, NULL);

    LocalFree(sd);
}

void use_eas(int i) {
    struct {
        ULONG next;
        UCHAR flags, name_len;
        USHORT value_len;
        char data[32];
    } ea = { 0, 0, 4, 5, "NAME\0value" };

    HANDLE h = open_rw(L"a");
    IO_STATUS_BLOCK io;

    ea.value_len = i % 2 ? 5 : 0; // 0 removes it

    NtSetEaFile(h, &io, &ea, sizeof(ea));
    NtQueryEaFile(h, &io, buf, 4096, FALSE, NULL, 0, NULL, TRUE);
    NtQueryEaFile(h, &io, buf, 8, FALSE, NULL, 0, NULL, TRUE);
    close(h);
}

void use_reparse_points(int i) {
    REPARSE_GUID_DATA_BUFFER r = { .ReparseTag = 0x80000023, .ReparseDataLength = 0 }; // a socket
    HANDLE h = open_file(L"reparse", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_ALWAYS,
                         FILE_FLAG_OPEN_REPARSE_POINT);
    DWORD n;

    DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &r, REPARSE_HEADER, NULL, 0, &n, NULL);
    DeviceIoControl(h, FSCTL_GET_REPARSE_POINT, NULL, 0, buf, 4096, &n, NULL);

    r.ReparseTag++;

    DeviceIoControl(h, FSCTL_DELETE_REPARSE_POINT, &r, REPARSE_HEADER, NULL, 0, &n, NULL); // the wrong tag

    r.ReparseTag--;

    DeviceIoControl(h, FSCTL_DELETE_REPARSE_POINT, &r, REPARSE_HEADER, NULL, 0, &n, NULL);
    close(h);
}

void get_object_id(int i) {
    HANDLE h = open_rw(L"a");
    DWORD n;

    DeviceIoControl(h, FSCTL_CREATE_OR_GET_OBJECT_ID, NULL, 0, buf, sizeof(FILE_OBJECTID_BUFFER), &n, NULL);
    close(h);
}
