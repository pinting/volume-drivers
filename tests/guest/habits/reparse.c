// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for reparse points.

#include "habits.h"

#define REPARSE_HEADER 8 // for Microsoft's own tags

// Trying to delete the reparse point of something that isn't one returns an error, and doesn't lose
// anything.
void check_not_a_reparse_point(void) {
    static const wchar_t* const names[] = { L"plain file", L"plain folder" };
    REPARSE_GUID_DATA_BUFFER none = { .ReparseTag = IO_REPARSE_TAG_SYMLINK };
    DWORD got;

    make_file(names[0], "contents");
    CreateDirectoryW(get_path(names[1]), NULL);

    for (int i = 0; i < 2; i++) {
        HANDLE h = open_file(names[i], FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING,
                             FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS);

        SetLastError(0);

        if (DeviceIoControl(h, FSCTL_DELETE_REPARSE_POINT, &none, REPARSE_HEADER, NULL, 0, &got, NULL) ||
            GetLastError() != ERROR_NOT_A_REPARSE_POINT)
            report("removing the reparse point of a %ls: error %lu", names[i], GetLastError());

        CloseHandle(h);
    }

    if (!has_content(names[0], "contents"))
        report("the plain file's contents are gone");
}

// A WSL symlink with too little data either gets refused or stored as it is (NTFS doesn't check
// it).
void check_short_symlink(void) {
    REPARSE_GUID_DATA_BUFFER link = { .ReparseTag = 0xA000001D };
    LARGE_INTEGER size = { .QuadPart = 0 };
    DWORD got;

    for (WORD len = 0; len < 4; len++) {
        HANDLE h;

        make_file(L"short link", "x");

        h = open_file(L"short link", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                      FILE_FLAG_OPEN_REPARSE_POINT);

        link.ReparseDataLength = len;

        DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &link, REPARSE_HEADER + len, NULL, 0, &got, NULL);
        CloseHandle(h);

        h = open_file(L"short link", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT);

        if (!GetFileSizeEx(h, &size) || size.QuadPart > 16)
            report("a symlink of %u bytes made a file of %lld bytes, error %lu", len, size.QuadPart, GetLastError());

        CloseHandle(h);
        DeleteFileW(get_path(L"short link"));
    }
}

// Setting a reparse point using a handle for a stream either gets refused or applies to the file.
// The stream has to keep its data in both cases.
void check_reparse_through_a_stream(void) {
    REPARSE_GUID_DATA_BUFFER link = { .ReparseTag = 0xA000001D, .ReparseDataLength = 10 };
    char got[16] = { 0 };
    DWORD n = 0;
    HANDLE h;
    BOOL set;

    make_file(L"has a stream", "contents");
    make_file(L"has a stream:s", "in a stream");
    memcpy(&link.ReparseGuid, "\2\0\0\0target", 10); // Microsoft's tags don't have a GUID, so this is where the data goes

    h = open_file(L"has a stream:s", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING,
                  FILE_FLAG_OPEN_REPARSE_POINT);

    set = DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &link, REPARSE_HEADER + 10, NULL, 0, &n, NULL);

    CloseHandle(h);

    h = open_file(L"has a stream:s", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT);

    if (!ReadFile(h, got, sizeof(got), &n, NULL) || n != 11 || memcmp(got, "in a stream", 11))
        report("the stream has %lu bytes, '%.15s', after a reparse point was set through it (%d)", n, got, set);

    CloseHandle(h);

    if (set && !(GetFileAttributesW(get_path(L"has a stream")) & FILE_ATTRIBUTE_REPARSE_POINT))
        report("a reparse point set through a stream isn't there");

    if (set) { // Btrfs returns a Linux symlink as a Windows one
        BYTE through[2][512] = { 0 };

        for (int i = 0; i < 2; i++) {
            h = open_file(i ? L"has a stream:s" : L"has a stream", GENERIC_READ, SHARE_ALL, OPEN_EXISTING,
                          FILE_FLAG_OPEN_REPARSE_POINT);

            if (!DeviceIoControl(h, FSCTL_GET_REPARSE_POINT, NULL, 0, through[i], sizeof(through[i]), &n, NULL))
                report("reading it through the %s: error %lu", i ? "stream" : "file", GetLastError());

            CloseHandle(h);
        }

        if (memcmp(through[0], through[1], sizeof(through[0])))
            report("through the stream the file has another reparse point");
    }

    if (!set && !has_content(L"has a stream", "contents"))
        report("the file's contents are gone after a reparse point was refused");

    DeleteFileW(get_path(L"has a stream"));
}

// If a symlink points to a file that doesn't exist yet, creating it does so there rather than at
// the link.
void check_new_file_through_a_link(void) {
    HANDLE h;

    DeleteFileW(get_path(L"leads there"));
    DeleteFileW(get_path(L"there"));

    if (!CreateSymbolicLinkW(get_path(L"leads there"), L"there", 0)) {
        report("making the link: error %lu", GetLastError());

        return;
    }

    h = open_file(L"leads there", GENERIC_WRITE, SHARE_ALL, CREATE_NEW, 0);

    write_at(h, 0, "new", 3);
    CloseHandle(h);

    if (!has_content(L"there", "new"))
        report("the new file isn't where the link leads");

    h = CreateFileW(get_path(L"leads there"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, 0, NULL);

    if (h != INVALID_HANDLE_VALUE || GetLastError() != ERROR_FILE_EXISTS)
        report("a second one: error %lu", GetLastError());

    h = CreateFileW(get_path(L"leads there"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, FILE_FLAG_OPEN_REPARSE_POINT,
                    NULL);

    if (h != INVALID_HANDLE_VALUE || GetLastError() != ERROR_FILE_EXISTS)
        report("one in the link's own place: error %lu", GetLastError());

    DeleteFileW(get_path(L"leads there"));
    DeleteFileW(get_path(L"there"));
}

// You only need the right to write data to make a file sparse or to delete its reparse point.
void check_who_may_write_data(void) {
    REPARSE_GUID_DATA_BUFFER none = { .ReparseTag = IO_REPARSE_TAG_SYMLINK };
    HANDLE h;
    DWORD got;

    make_file(L"written to", "x");

    h = open_file(L"written to", FILE_WRITE_DATA | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT);

    if (!DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &got, NULL))
        report("making it sparse: error %lu", GetLastError());

    if (DeviceIoControl(h, FSCTL_DELETE_REPARSE_POINT, &none, REPARSE_HEADER, NULL, 0, &got, NULL) ||
        GetLastError() != ERROR_NOT_A_REPARSE_POINT)
        report("removing a reparse point: error %lu", GetLastError());

    CloseHandle(h);
}

static void flush_volume(void) {
    wchar_t name[] = L"\\\\.\\X:";
    HANDLE volume;

    name[4] = dir[0];
    volume = CreateFileW(name, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (!FlushFileBuffers(volume))
        report("flushing the volume: error %lu", GetLastError());

    CloseHandle(volume);
}

// If you still have a deleted symlink open, writing to it can either work or fail. But it mustn't
// change the file that now has its name.
void check_write_to_a_deleted_link(void) {
    LARGE_INTEGER size = { .QuadPart = 3 };
    DWORD written;
    HANDLE h;

    if (!CreateSymbolicLinkW(get_path(L"deleted link"), L"nowhere", 0)) {
        report("making the link: error %lu", GetLastError());

        return;
    }

    flush_volume();

    h = open_file(L"deleted link", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT);

    if (!DeleteFileW(get_path(L"deleted link")))
        report("deleting it: error %lu", GetLastError());

    flush_volume();
    make_file(L"deleted link", "another file");
    flush_volume();

    // it doesn't matter whether these succeed
    WriteFile(h, "text", 4, &written, NULL);
    SetFilePointerEx(h, size, NULL, FILE_BEGIN);
    SetEndOfFile(h);
    flush_volume();
    CloseHandle(h);
    flush_volume();

    if (!has_content(L"deleted link", "another file"))
        report("the file that has its name now has lost its contents");
}
