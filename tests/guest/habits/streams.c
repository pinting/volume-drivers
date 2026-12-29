// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for named streams.

#include "habits.h"

static int count_streams(HANDLE h, const wchar_t* name) {
    static uint64_t buf[1024];
    FILE_STREAM_INFO* s = (FILE_STREAM_INFO*)buf;
    int n = 0;

    if (!GetFileInformationByHandleEx(h, FileStreamInfo, buf, sizeof(buf))) {
        report("listing the streams: error %lu", GetLastError());

        return 0;
    }

    for (;;) {
        if (!name ||
            (s->StreamNameLength == wcslen(name) * sizeof(WCHAR) && !memcmp(s->StreamName, name, s->StreamNameLength)))
            n++;

        if (!s->NextEntryOffset)
            return n;

        s = (FILE_STREAM_INFO*)((char*)s + s->NextEntryOffset);
    }
}

void check_streams_of_a_file(void) {
    HANDLE h;

    make_file(L"str", "file");
    make_file(L"str:one", "first");
    make_file(L"str:two", "second");

    h = open_file(L"str:one", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    if (count_streams(h, NULL) != 3 || count_streams(h, L":two:$DATA") != 1)
        report("a stream's handle shows %d streams of the file's 3", count_streams(h, NULL));

    if (!zero_range(h, 1, 3))
        report("zeroing a part of a stream: error %lu", GetLastError());
    else if (!has_at(h, 0, "f\0\0st", 5))
        report("the zeroed part of a stream isn't zeros");

    CloseHandle(h);

    if (!has_content(L"str:two:$data", "second") || !has_content(L"str::$data", "file"))
        report("the names with a small $data");

    DeleteFileW(get_path(L"str")); // the host wouldn't know what to compare the streams with
}

// Names that a driver might use internally are either refused, or are streams like any other.
void check_stream_names(void) {
    static const wchar_t* const names[] = { L"DOSATTRIB", L"EA", L"reparse", L"casesensitive" };

    for (size_t i = 0; i < ARRAYSIZE(names); i++) {
        rename_request ri = { 0 };
        wchar_t whole[64];
        HANDLE h;
        bool done;

        make_file(L"own", "file");
        SetFileAttributesW(get_path(L"own"), FILE_ATTRIBUTE_HIDDEN);
        make_file(L"own:s", "stream");

        h = open_file(L"own:s", DELETE | SYNCHRONIZE, SHARE_ALL, OPEN_EXISTING, 0);

        swprintf(ri.FileName, MAX_PATH, L":%ls", names[i]);

        ri.FileNameLength = (DWORD)(wcslen(ri.FileName) * sizeof(WCHAR));
        done = SetFileInformationByHandle(h, INFO_RENAME_EX, &ri, sizeof(ri));

        CloseHandle(h);
        swprintf(whole, 64, L"own:%ls", done ? names[i] : L"s");

        if (!has_content(whole, "stream"))
            report("%ls doesn't hold the stream", whole);

        if ((GetFileAttributesW(get_path(L"own")) & ~FILE_ATTRIBUTE_ARCHIVE) != FILE_ATTRIBUTE_HIDDEN)
            report("the attributes are %lx after a stream became %ls", GetFileAttributesW(get_path(L"own")), names[i]);

        SetFileAttributesW(get_path(L"own"), FILE_ATTRIBUTE_NORMAL);
        DeleteFileW(get_path(L"own"));
    }
}

// A stream gets deleted while it's open, and then another one is created with the same name.
void check_stream_deleted_and_made_again(void) {
    HANDLE h, again, vol;
    wchar_t root[] = L"\\\\.\\X:";

    make_file(L"has one", "contents");
    make_file(L"has one:stream", "the first");

    h = open_file(L"has one:stream", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    if (!DeleteFileW(get_path(L"has one:stream")))
        report("deleting it: error %lu", GetLastError());

    again = CreateFileW(get_path(L"has one:stream"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, 0, NULL);

    if (again == INVALID_HANDLE_VALUE) { // NTFS keeps the name until the stream has been closed
        if (GetLastError() != ERROR_ACCESS_DENIED && GetLastError() != ERROR_FILE_EXISTS)
            report("making it again: error %lu", GetLastError());

        CloseHandle(h);
        DeleteFileW(get_path(L"has one"));

        return;
    }

    write_at(again, 0, "the second one", 14);
    CloseHandle(again);

    // the driver frees the new one once it's on disk and nobody has it open
    root[4] = dir[0];
    vol = CreateFileW(root, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    for (int i = 0; i < 3; i++) {
        FlushFileBuffers(vol);
        Sleep(200);
    }

    CloseHandle(vol);

    if (!has_content(L"has one:stream", "the second one"))
        report("the new stream has other contents while the old one is open");

    if (!has_at(h, 0, "the first", 9))
        report("the old one has other contents");

    CloseHandle(h);

    if (!has_content(L"has one:stream", "the second one"))
        report("the new stream has other contents after the old one was closed");

    DeleteFileW(get_path(L"has one"));
}

// A new file is created by opening a stream. Making it read-only doesn't prevent this handle from
// writing to the stream.
void check_read_only_from_the_start(void) {
    HANDLE h = CreateFileW(get_path(L"born read-only:stream"), GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW,
                           FILE_ATTRIBUTE_READONLY, NULL);

    if (h == INVALID_HANDLE_VALUE)
        report("creating it: error %lu", GetLastError());
    else {
        write_at(h, 0, "text", 4);
        CloseHandle(h);

        if (!has_content(L"born read-only:stream", "text"))
            report("the stream has other contents");

        if (!has_content(L"born read-only", ""))
            report("the file isn't empty");
    }

    SetFileAttributesW(get_path(L"born read-only"), FILE_ATTRIBUTE_NORMAL);
    DeleteFileW(get_path(L"born read-only"));
}

// A stream isn't a directory, so you can't list it or create anything in it.
static void check_not_a_folder(HANDLE h) {
    OBJECT_ATTRIBUTES attributes;
    UNICODE_STRING name;
    IO_STATUS_BLOCK iosb;
    BYTE out[1024];
    HANDLE inside;

    RtlInitUnicodeString(&name, L"file");
    InitializeObjectAttributes(&attributes, &name, OBJ_CASE_INSENSITIVE, h, NULL);

    if (NtCreateFile(&inside, GENERIC_WRITE | SYNCHRONIZE, &attributes, &iosb, NULL, 0, SHARE_ALL, FILE_OPEN_IF,
                     FILE_SYNCHRONOUS_IO_NONALERT, NULL, 0) >= 0) {
        report("a file was created in it");
        CloseHandle(inside);
    }

    if (GetFileInformationByHandleEx(h, FileIdBothDirectoryInfo, out, sizeof(out)))
        report("it could be listed");
}

// A stream of a directory contains data, in the same way as that of a file.
void check_stream_of_a_folder(void) {
    HANDLE h;

    CreateDirectoryW(get_path(L"has a stream"), NULL);

    h = open_file(L"has a stream:stream", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    write_at(h, 0, "text", 4);

    if (!FlushFileBuffers(h))
        report("flushing it: error %lu", GetLastError());

    check_not_a_folder(h);

    if (!has_at(h, 0, "text", 4))
        report("it has other contents");

    CloseHandle(h);

    if (!has_content(L"has a stream:stream", "text"))
        report("it has other contents after it was closed");

    make_file(L"has a stream:stream", "new");

    if (!has_content(L"has a stream:stream", "new"))
        report("it has other contents after it was overwritten");

    RemoveDirectoryW(get_path(L"has a stream"));
}
