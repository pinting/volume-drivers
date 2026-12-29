// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for opening files by ID.

#include "habits.h"

#define INFO_EXTD_DIRECTORY 19
#define STATUS_NOT_BY_ID ((NTSTATUS)0xC000000D) // STATUS_INVALID_PARAMETER

static bool get_id(const wchar_t* name, FILE_ID_INFO* id) {
    HANDLE h = open_file(name, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    bool ok = GetFileInformationByHandleEx(h, FileIdInfo, id, sizeof(*id));

    CloseHandle(h);

    return ok;
}

static bool can_open_by_id(const wchar_t* hint, const FILE_ID_INFO* id) {
    FILE_ID_DESCRIPTOR fid = { .dwSize = sizeof(fid), .Type = ExtendedFileIdType, .ExtendedFileId = id->FileId };
    HANDLE vol = open_file(hint, GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    HANDLE h = OpenFileById(vol, &fid, GENERIC_READ, SHARE_ALL, NULL, FILE_FLAG_BACKUP_SEMANTICS);
    DWORD error = GetLastError();

    CloseHandle(vol);

    if (h == INVALID_HANDLE_VALUE) {
        SetLastError(error);

        return false;
    }

    CloseHandle(h);

    return true;
}

// A directory that has just been moved, and the files in it, can still be found by ID.
void check_ids_after_a_move(void) {
    FILE_ID_INFO folder, file;

    CreateDirectoryW(get_path(L"from"), NULL);
    CreateDirectoryW(get_path(L"to"), NULL);
    CreateDirectoryW(get_path(L"from\\moved"), NULL);
    make_file(L"from\\moved\\file", "x");

    if (!get_id(L"from\\moved", &folder) || !get_id(L"from\\moved\\file", &file) || !can_open_by_id(L"to", &file)) {
        printf("no files by ID here: error %lu\n", GetLastError());

        return;
    }

    if (!MoveFileW(get_path(L"from\\moved"), get_path(L"to\\moved")))
        report("moving the folder: error %lu", GetLastError());

    if (!can_open_by_id(L"to", &folder))
        report("the moved folder by its ID: error %lu", GetLastError());

    if (!can_open_by_id(L"to", &file))
        report("a file in it by its ID: error %lu", GetLastError());

    if (!has_content(L"to\\moved\\file", "x"))
        report("the file isn't there");
}

// A directory listing with IDs returns the right one for each file.
void check_ids_in_a_listing(void) {
    static const wchar_t* const names[] = { L"one", L"two" };
    static uint64_t buf[2048];
    int seen = 0;
    HANDLE h;

    CreateDirectoryW(get_path(L"listed"), NULL);
    make_file(L"listed\\one", "1");
    make_file(L"listed\\two", "2");

    h = open_file(L"listed", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    while (GetFileInformationByHandleEx(h, INFO_EXTD_DIRECTORY, buf, sizeof(buf))) {
        const char* p = (const char*)buf;

        for (;;) {
            const struct {
                ULONG next, index;
                LARGE_INTEGER times[4], end, alloc;
                ULONG atts, name_len, extended_attribute, tag;
                FILE_ID_128 id;
                WCHAR name[1];
            }* e = (const void*)p;

            for (int i = 0; i < 2; i++) {
                wchar_t path[32];
                FILE_ID_INFO id;

                if (e->name_len != wcslen(names[i]) * sizeof(WCHAR) || memcmp(e->name, names[i], e->name_len))
                    continue;

                seen++;

                swprintf(path, 32, L"listed\\%ls", names[i]);

                if (!get_id(path, &id) || memcmp(&id.FileId, &e->id, sizeof(e->id)))
                    report("%ls has another ID in the listing", names[i]);
            }

            if (!e->next)
                break;

            p += e->next;
        }
    }

    if (seen != 2)
        printf("no listing with IDs here: error %lu\n", GetLastError());

    CloseHandle(h);
}

static void open_by_short_id(HANDLE hint, LARGE_INTEGER id, const char* by) {
    FILE_ID_DESCRIPTOR fid = { .dwSize = sizeof(fid), .Type = FileIdType, .FileId = id };
    HANDLE h = OpenFileById(hint, &fid, GENERIC_READ, SHARE_ALL, NULL, 0);
    char data[8] = "";
    DWORD read;

    if (h == INVALID_HANDLE_VALUE) {
        report("by a handle of %s: error %lu", by, GetLastError());

        return;
    }

    if (!ReadFile(h, data, sizeof(data), &read, NULL) || read != 5 || memcmp(data, "short", 5))
        report("by a handle of %s: another file", by);

    CloseHandle(h);
}

// Files can be opened using their 8-byte ID. The handle that identifies the volume can be for a
// file, a directory or the volume itself.
void check_ids_of_8_bytes(void) {
    wchar_t name[] = L"\\\\.\\X:";
    BY_HANDLE_FILE_INFORMATION info;
    HANDLE file, folder, volume;
    LARGE_INTEGER id;

    make_file(L"short", "short");
    CreateDirectoryW(get_path(L"beside"), NULL);

    name[4] = get_path(L"short")[0];
    file = open_file(L"short", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    folder = open_file(L"beside", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    volume = CreateFileW(name, GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (!GetFileInformationByHandle(file, &info))
        report("no ID: error %lu", GetLastError());

    id.LowPart = info.nFileIndexLow;
    id.HighPart = (LONG)info.nFileIndexHigh;

    open_by_short_id(file, id, "the file");
    open_by_short_id(folder, id, "a folder");
    open_by_short_id(volume, id, "the volume");

    CloseHandle(file);
    CloseHandle(folder);
    CloseHandle(volume);
}

static HANDLE open_by_its_id(const wchar_t* name, DWORD access, DWORD flags) {
    FILE_ID_DESCRIPTOR fid = { .dwSize = sizeof(fid), .Type = ExtendedFileIdType };
    HANDLE folder, h;
    FILE_ID_INFO id;

    if (!get_id(name, &id))
        return INVALID_HANDLE_VALUE;

    fid.ExtendedFileId = id.FileId;
    folder = open_file(L".", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
    h = OpenFileById(folder, &fid, access, SHARE_ALL, NULL, FILE_FLAG_BACKUP_SEMANTICS | flags);

    if (h == INVALID_HANDLE_VALUE)
        report("opening %ls by its ID: error %lu", name, GetLastError());

    CloseHandle(folder);

    return h;
}

static void expect_path(HANDLE h, const wchar_t* name) {
    wchar_t path[MAX_PATH] = L"";

    GetFinalPathNameByHandleW(h, path, MAX_PATH, 0);

    if (wcslen(path) < wcslen(name) || wcscmp(path + wcslen(path) - wcslen(name), name))
        report("%ls is called %ls", name, path);
}

// If you've opened a file or directory by ID, you can get its path and create a link to it. You
// can't rename or delete it, as that would need one of its names.
void check_paths_by_id(void) {
    static const wchar_t* const names[] = { L"by id\\folder", L"by id\\folder\\file" };
    FILE_DISPOSITION_INFO gone = { TRUE };
    NTSTATUS status;
    HANDLE h;

    CreateDirectoryW(get_path(L"by id"), NULL);
    CreateDirectoryW(get_path(names[0]), NULL);
    make_file(names[1], "x");

    for (int i = 0; i < 2; i++) {
        h = open_by_its_id(names[i], GENERIC_READ | DELETE, 0);

        expect_path(h, names[i]);

        if ((status = set_name(h, NT_RENAME, L"by id\\renamed", false)) != STATUS_NOT_BY_ID)
            report("renaming %ls: %08lx", names[i], status);

        if (SetFileInformationByHandle(h, FileDispositionInfo, &gone, sizeof(gone)))
            report("%ls was deleted", names[i]);
        else if (GetLastError() != ERROR_INVALID_PARAMETER)
            report("deleting %ls: error %lu", names[i], GetLastError());

        if (i && (status = set_name(h, NT_LINK, L"by id\\linked", false)) != 0)
            report("linking to %ls: %08lx", names[i], status);

        CloseHandle(h);
    }

    if (!has_content(L"by id\\linked", "x"))
        report("the link has other contents");

    DeleteFileW(get_path(L"by id\\linked"));

    h = open_by_its_id(names[1], GENERIC_READ | DELETE, FILE_FLAG_DELETE_ON_CLOSE);

    CloseHandle(h);

    if (GetFileAttributesW(get_path(names[1])) == INVALID_FILE_ATTRIBUTES)
        report("it was deleted on close");

    DeleteFileW(get_path(names[1]));
    RemoveDirectoryW(get_path(names[0]));
    RemoveDirectoryW(get_path(L"by id"));
}
