// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Files by their IDs.

#include "habits.h"

#define INFO_EXTD_DIRECTORY 19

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

// A folder that has just been moved, and what's in it, are found by their IDs as before.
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

// A listing with IDs gives each file its own.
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
