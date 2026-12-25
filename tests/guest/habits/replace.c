// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Files that are replaced, overwritten or deleted.

#include "habits.h"

#define NT_LINKS 46
#define NT_LINK_IDS 62

// A program's open file isn't replaced under it, unless it allowed that (FILE_SHARE_DELETE)
void check_replace_an_open_file(void) {
    HANDLE h, user;

    make_file(L"doc", "the document");
    make_file(L"new", "another");

    user = open_file(L"doc", GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ, OPEN_EXISTING, 0);

    if (MoveFileExW(get_path(L"new"), get_path(L"doc"), MOVEFILE_REPLACE_EXISTING)) {
        report("MoveFileEx replaced a file that is in use");
        make_file(L"new", "another");
    }

    h = open_file(L"new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (rename_to(h, L"doc", RENAME_REPLACE | RENAME_POSIX))
        report("a POSIX rename replaced a file that is in use");

    CloseHandle(h);
    CloseHandle(user);

    if (!has_content(L"doc", "the document"))
        report("the document has other data");

    make_file(L"new", "another");

    user = open_file(L"doc", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    h = open_file(L"new", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(h, L"doc", RENAME_REPLACE | RENAME_POSIX))
        report("a POSIX rename over a file whose user allows it: error %lu", GetLastError());

    CloseHandle(h);

    if (!has_at(user, 0, "the document", 12))
        report("the replaced file's user lost its data");

    CloseHandle(user);

    if (!has_content(L"doc", "another"))
        report("the new file isn't there");
}

// What rm -r, git and package managers use for read-only files.
void check_delete_read_only(void) {
    DWORD flags = DISPOSE_DELETE | DISPOSE_POSIX | DISPOSE_IGNORE_READONLY;
    HANDLE h;

    make_file(L"readonly", "x");
    SetFileAttributesW(get_path(L"readonly"), FILE_ATTRIBUTE_READONLY);

    if (DeleteFileW(get_path(L"readonly")))
        report("DeleteFile deleted a read-only file");

    h = open_file(L"readonly", DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!SetFileInformationByHandle(h, INFO_DISPOSITION_EX, &flags, sizeof(flags)))
        report("deleting it whatever its attribute: error %lu", GetLastError());

    CloseHandle(h);

    if (GetFileAttributesW(get_path(L"readonly")) != INVALID_FILE_ATTRIBUTES)
        report("it is still there");
}

// A file can become a hidden one when it is overwritten; a hidden one isn't overwritten by accident.
void check_overwrite_hidden(void) {
    HANDLE h;

    make_file(L"hide", "x");

    h = open_file(L"hide", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, FILE_ATTRIBUTE_HIDDEN);

    CloseHandle(h);

    if (!(GetFileAttributesW(get_path(L"hide")) & FILE_ATTRIBUTE_HIDDEN))
        report("the file isn't hidden");

    h = CreateFileW(get_path(L"hide"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

    if (h != INVALID_HANDLE_VALUE) {
        report("a hidden file was overwritten by one that isn't");
        CloseHandle(h);
    }
}

// Windows sets these two itself: from a caller they mean nothing, and a plain file must stay readable.
void check_attributes_of_others(void) {
    FILE_BASIC_INFO b = { .FileAttributes = FILE_ATTRIBUTE_ARCHIVE | FILE_ATTRIBUTE_REPARSE_POINT |
                          FILE_ATTRIBUTE_SPARSE_FILE };

    HANDLE h;
    DWORD atts;

    make_file(L"atts", "plain");

    h = open_file(L"atts", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    SetFileInformationByHandle(h, FileBasicInfo, &b, sizeof(b));
    CloseHandle(h);

    atts = GetFileAttributesW(get_path(L"atts"));

    if (atts & (FILE_ATTRIBUTE_REPARSE_POINT | FILE_ATTRIBUTE_SPARSE_FILE))
        report("a plain file has attributes %lx", atts);

    if (!has_content(L"atts", "plain"))
        report("its data is gone");
}

// What a file held before someone emptied it doesn't come back when it grows, also not from the cache.
void check_emptied_while_open(void) {
    HANDLE h = open_file(L"emptied", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0), other;
    OVERLAPPED at = { .Offset = 60 * 4096 };
    DWORD n;

    fill_pages(h, 64, 'a');

    other = open_file(L"emptied", GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    if (GetFileSize(h, NULL) != 0)
        report("the emptied file has %lu bytes", GetFileSize(h, NULL));

    if (!WriteFile(h, "b", 1, &n, &at))
        report("writing to it: error %lu", GetLastError());

    check_pages(h, 0, 60, 0, "the emptied file");
    CloseHandle(other);
    CloseHandle(h);
}

typedef struct {
    const char* what;
    ULONG class;
    const wchar_t* name;
} name_request;

// names: how many the file had; the second one stays.
static void check_new_name(const name_request* request, int names) {
    HANDLE h = open_file(L"deleted", GENERIC_READ | GENERIC_WRITE | DELETE, SHARE_ALL, OPEN_EXISTING, 0);
    IO_STATUS_BLOCK iosb;
    uint64_t out[64];
    NTSTATUS status;

    if (!DeleteFileW(get_path(L"deleted")))
        report("deleting it: error %lu", GetLastError());

    // (the answer may be anything)
    NtQueryInformationFile(h, &iosb, out, sizeof(out), NT_LINKS);
    NtQueryInformationFile(h, &iosb, out, sizeof(out), NT_LINK_IDS);

    status = set_name(h, request->class, request->name);

    // with a name left it's still a file, so it can have one more
    if (request->class == NT_LINK && names == 2) {
        if (status < 0)
            report("%s of a deleted file with another name: %08lx", request->what, status);
        else if (!has_content(request->name, "x"))
            report("the new name of a deleted file doesn't have its contents");
    } else if (status >= 0)
        report("%s of a deleted file with %d names worked", request->what, names);

    CloseHandle(h);
    DeleteFileW(get_path(request->name));

    if (GetFileAttributesW(get_path(L"deleted")) != INVALID_FILE_ATTRIBUTES)
        report("the file is still there after %s", request->what);
}

// A handle to a file that somebody else has deleted: nothing gives it a name again.
void check_deleted_file(void) {
    static const name_request requests[] = {
        { "rename in its folder", NT_RENAME, L"came back" },
        { "rename to another folder", NT_RENAME, L"elsewhere\\came back" },
        { "link", NT_LINK, L"came back" },
    };

    CreateDirectoryW(get_path(L"elsewhere"), NULL);

    for (size_t i = 0; i < ARRAYSIZE(requests); i++) {
        make_file(L"deleted", "x");
        check_new_name(&requests[i], 1);
    }

    for (size_t i = 0; i < ARRAYSIZE(requests); i++) {
        make_file(L"deleted", "x");

        if (!CreateHardLinkW(get_path(L"its other name"), get_path(L"deleted"), NULL)) {
            DeleteFileW(get_path(L"deleted"));

            return; // there are no links here
        }

        check_new_name(&requests[i], 2);

        if (!has_content(L"its other name", "x"))
            report("its other name lost the file after %s", requests[i].what);

        DeleteFileW(get_path(L"its other name"));
    }
}

// A file is there until its last handle is closed, whichever of its names that is by.
void check_deleted_by_both_names(void) {
    HANDLE one, two;

    make_file(L"one name", "still here");

    if (!CreateHardLinkW(get_path(L"two names"), get_path(L"one name"), NULL)) {
        DeleteFileW(get_path(L"one name"));

        return; // there are no links here
    }

    one = open_file(L"one name", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);
    two = open_file(L"two names", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!DeleteFileW(get_path(L"one name")) || !DeleteFileW(get_path(L"two names")))
        report("deleting both names: error %lu", GetLastError());

    CloseHandle(one);

    if (!has_at(two, 0, "still here", 10))
        report("its data went with the handle by the other name");

    write_at(two, 100000, "more", 4);
    FlushFileBuffers(two);

    if (!has_at(two, 100000, "more", 4))
        report("what was written after that isn't there");

    CloseHandle(two);
}
