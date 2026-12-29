// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Deletes a directory containing names that Windows can't open. WinBtrfs lets programs create these
// if they ask for it, for names such as "a:b" that are valid on Linux. Administrators can still
// open such files by ID.

#include "anyreq.h"

#define DELETE_ANYHOW 0x13 // FILE_DISPOSITION_FLAG_DELETE | _POSIX_SEMANTICS | _IGNORE_READONLY_ATTRIBUTE
#define DISPOSITION_EX ((FILE_INFO_BY_HANDLE_CLASS)21)
#define OPEN_ANYHOW (FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT)
// FSCTL_BTRFS_CREATE_SUBVOL
#define CREATE_SUBVOL CTL_CODE(FILE_DEVICE_UNKNOWN, 0x82a, METHOD_IN_DIRECT, FILE_ANY_ACCESS)
#define RIGHTS (DELETE | FILE_LIST_DIRECTORY | FILE_READ_ATTRIBUTES | SYNCHRONIZE)

static void use_privilege(const wchar_t* name) {
    TOKEN_PRIVILEGES privileges = { .PrivilegeCount = 1, .Privileges[0].Attributes = SE_PRIVILEGE_ENABLED };
    HANDLE token;

    LookupPrivilegeValueW(NULL, name, &privileges.Privileges[0].Luid);
    OpenProcessToken(GetCurrentProcess(), TOKEN_ADJUST_PRIVILEGES, &token);
    AdjustTokenPrivileges(token, FALSE, &privileges, 0, NULL, NULL);
    CloseHandle(token);
}

static bool remove_open(HANDLE h, const wchar_t* name);

static bool remove_entry(HANDLE folder, const FILE_ID_BOTH_DIR_INFO* entry) {
    FILE_ID_DESCRIPTOR id = { .dwSize = sizeof(id), .Type = FileIdType, .FileId = entry->FileId };
    wchar_t name[256];
    HANDLE h;

    swprintf(name, ARRAYSIZE(name), L"%.*ls", (int)(entry->FileNameLength / sizeof(wchar_t)), entry->FileName);

    if (!wcscmp(name, L".") || !wcscmp(name, L".."))
        return true;

    h = OpenFileById(folder, &id, RIGHTS, SHARE_ALL, NULL, OPEN_ANYHOW);

    if (h == INVALID_HANDLE_VALUE) {
        printf("opening ID %llx: error %lu\n", entry->FileId.QuadPart, GetLastError());

        return false;
    }

    return remove_open(h, name);
}

static bool empty_folder(HANDLE h) {
    static const FILE_INFO_BY_HANDLE_CLASS classes[] = { FileIdBothDirectoryRestartInfo, FileIdBothDirectoryInfo };
    uint8_t* entries = malloc(65536);
    bool ok = true;

    for (int i = 0; GetFileInformationByHandleEx(h, classes[i], entries, 65536); i = 1) {
        const FILE_ID_BOTH_DIR_INFO* entry = (const FILE_ID_BOTH_DIR_INFO*)entries;

        while (true) {
            ok &= remove_entry(h, entry);

            if (!entry->NextEntryOffset)
                break;

            entry = (const FILE_ID_BOTH_DIR_INFO*)((const uint8_t*)entry + entry->NextEntryOffset);
        }
    }

    free(entries);

    return ok;
}

// Deletes an open file or directory, and closes the handle.
static bool remove_open(HANDLE h, const wchar_t* name) {
    FILE_ATTRIBUTE_TAG_INFO tag = { 0 };
    DWORD flags = DELETE_ANYHOW;
    bool ok = true;

    GetFileInformationByHandleEx(h, FileAttributeTagInfo, &tag, sizeof(tag));

    if (tag.FileAttributes & FILE_ATTRIBUTE_DIRECTORY && !(tag.FileAttributes & FILE_ATTRIBUTE_REPARSE_POINT))
        ok = empty_folder(h);

    if (!SetFileInformationByHandle(h, DISPOSITION_EX, &flags, sizeof(flags))) {
        printf("deleting %ls: error %lu\n", name, GetLastError());

        ok = false;
    }

    CloseHandle(h);

    return ok;
}

bool remove_folder(const wchar_t* path) {
    HANDLE h;

    use_privilege(L"SeBackupPrivilege");
    use_privilege(L"SeRestorePrivilege");

    h = CreateFileW(path, RIGHTS, SHARE_ALL, NULL, OPEN_EXISTING, OPEN_ANYHOW, NULL);

    if (h == INVALID_HANDLE_VALUE) {
        printf("opening %ls: error %lu\n", path, GetLastError());

        return false;
    }

    return remove_open(h, path);
}

// Creates a subvolume with a colon in its name.
bool make_unopenable(const wchar_t* folder) {
    struct { BOOL readonly, posix; USHORT length; wchar_t name[3]; } request = { .posix = TRUE, .length = 6, .name = { L'a', L':', L'b' } };
    HANDLE h = CreateFileW(folder, FILE_ADD_SUBDIRECTORY | FILE_TRAVERSE, SHARE_ALL, NULL, OPEN_EXISTING, OPEN_ANYHOW, NULL);
    IO_STATUS_BLOCK iosb;
    NTSTATUS status = NtFsControlFile(h, NULL, NULL, NULL, &iosb, CREATE_SUBVOL, &request, sizeof(request), NULL, 0);

    if (status)
        printf("making a:b: status %lx\n", status);

    CloseHandle(h);

    return !status;
}
