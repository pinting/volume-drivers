// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for how named streams and the file that they belong to affect each other.

#include "habits.h"

static NTSTATUS open_native(const wchar_t* path, HANDLE root, ACCESS_MASK access, ULONG disposition, ULONG options,
                            HANDLE* h) {
    OBJECT_ATTRIBUTES attributes;
    IO_STATUS_BLOCK iosb;
    UNICODE_STRING name;
    NTSTATUS status;

    RtlInitUnicodeString(&name, path);
    InitializeObjectAttributes(&attributes, &name, OBJ_CASE_INSENSITIVE, root, NULL);

    status = NtCreateFile(h, access | SYNCHRONIZE, &attributes, &iosb, NULL, 0, SHARE_ALL, disposition,
                          options | FILE_SYNCHRONOUS_IO_NONALERT, NULL, 0);

    if (status < 0)
        *h = INVALID_HANDLE_VALUE;

    return status;
}

static NTSTATUS try_name(const wchar_t* name, ULONG disposition, ULONG options) {
    wchar_t path[MAX_PATH + 8];
    NTSTATUS status;
    HANDLE h;

    swprintf(path, ARRAYSIZE(path), L"\\??\\%ls", get_path(name));

    status = open_native(path, NULL, GENERIC_READ, disposition, options, &h);

    if (status >= 0)
        CloseHandle(h);

    return status;
}

static bool exists(const wchar_t* name) {
    HANDLE h = CreateFileW(get_path(name), FILE_READ_ATTRIBUTES, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return false;

    CloseHandle(h);

    return true;
}

void check_names_with_colons(void) {
    static const struct {
        const wchar_t* name;
        ULONG disposition, options;
        NTSTATUS status;
    } names[] = {
        { L"colons:", FILE_OPEN, 0, 0xC0000033 },
        { L"colons::", FILE_OPEN, 0, 0xC0000033 },
        { L"colons::$DATA", FILE_OPEN, 0, 0 },
        { L"colons:s:$data", FILE_OPEN, 0, 0 },
        { L"colons:S", FILE_OPEN, 0, 0 },
        { L"colons:s:", FILE_OPEN, 0, 0xC0000033 },
        { L"colons:s:$OTHER", FILE_OPEN, 0, 0xC0000033 },
        { L"colons:s:$DATA:x", FILE_OPEN, 0, 0xC0000033 },
        { L"colons:s\\x", FILE_OPEN, 0, 0xC0000033 },
        { L"colons:s/x", FILE_OPEN, 0, 0xC0000033 },
        { L"colons:none", FILE_OPEN, 0, 0xC0000034 },
        { L"colons:none", FILE_OVERWRITE, 0, 0xC0000034 },
        { L"colons:s", FILE_CREATE, 0, 0xC0000035 },
        { L"colons:s", FILE_OPEN, FILE_DIRECTORY_FILE, 0xC0000103 },
        { L"colons::$INDEX_ALLOCATION", FILE_OPEN, 0, 0xC0000103 },
        { L"no colons:s", FILE_OPEN, 0, 0xC0000034 },
        { L"folder with colons", FILE_OPEN, 0, 0 },
        { L"folder with colons::$DATA", FILE_OPEN, 0, 0xC00000BA },
        { L"folder with colons::$INDEX_ALLOCATION", FILE_OPEN, 0, 0 },
        { L"folder with colons:$I30:$INDEX_ALLOCATION", FILE_OPEN, 0, 0 },
        { L"folder with colons:other:$INDEX_ALLOCATION", FILE_OPEN, 0, 0xC000000D },
        { L"folder with colons:s", FILE_OPEN, 0, 0xC0000034 },
        { L"folder with colons:*?<>|\"", FILE_OPEN_IF, 0, 0 },
    };

    make_file(L"colons", "file");
    make_file(L"colons:s", "stream");
    CreateDirectoryW(get_path(L"folder with colons"), NULL);

    for (size_t i = 0; i < ARRAYSIZE(names); i++) {
        NTSTATUS status = try_name(names[i].name, names[i].disposition, names[i].options);

        if (status != names[i].status)
            report("%ls (%lu, %lx): %08lx instead of %08lx", names[i].name, names[i].disposition, names[i].options,
                   status, names[i].status);
    }

    DeleteFileW(get_path(L"colons"));
    RemoveDirectoryW(get_path(L"folder with colons"));
}

static bool is_told_name(HANDLE h, const wchar_t* end) {
    struct {
        FILE_NAME_INFO info;
        wchar_t rest[MAX_PATH];
    } name = { 0 };
    size_t length = wcslen(end);

    if (!GetFileInformationByHandleEx(h, FileNameInfo, &name, sizeof(name)))
        return false;

    return name.info.FileNameLength >= length * sizeof(WCHAR) &&
           !memcmp((char*)name.info.FileName + name.info.FileNameLength - length * sizeof(WCHAR), end,
                   length * sizeof(WCHAR));
}

void check_streams_by_a_handle(void) {
    HANDLE file, stream, again;
    NTSTATUS status;

    make_file(L"relative", "file");
    make_file(L"relative:Stream", "stream");

    file = open_file(L"relative", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    if ((status = open_native(L":stream", file, GENERIC_READ, FILE_OPEN, 0, &stream)) < 0)
        report("a stream by its file's handle: %08lx", status);
    else {
        if (!has_at(stream, 0, "stream", 6))
            report("a stream opened by its file's handle has other contents");

        if (!is_told_name(stream, L"\\relative:Stream") && !is_told_name(stream, L"\\relative:stream"))
            report("the stream's handle tells another name");

        again = ReOpenFile(stream, GENERIC_READ, SHARE_ALL, 0);

        if (again == INVALID_HANDLE_VALUE)
            report("opening it again: error %lu", GetLastError());
        else if (!has_at(again, 0, "stream", 6))
            report("opened again it's something else");

        CloseHandle(again);

        if ((status = open_native(L":stream", stream, GENERIC_READ, FILE_OPEN, 0, &again)) >= 0) {
            report("a stream was opened by the handle of a stream");
            CloseHandle(again);
        }

        CloseHandle(stream);
    }

    CloseHandle(file);
    DeleteFileW(get_path(L"relative"));
}

// Information returned for a stream's handle is that of the file, except for the size.
void check_file_of_a_stream(void) {
    FILE_BASIC_INFO basic = { 0 }, of_file = { 0 };
    FILE_STANDARD_INFO standard = { 0 };
    BY_HANDLE_FILE_INFORMATION all[2] = { 0 };
    HANDLE file, stream;

    make_file(L"whole", "the file");
    make_file(L"whole:part", "stream");
    SetFileAttributesW(get_path(L"whole"), FILE_ATTRIBUTE_HIDDEN);

    file = open_file(L"whole", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    stream = open_file(L"whole:part", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    GetFileInformationByHandle(file, &all[0]);
    GetFileInformationByHandle(stream, &all[1]);

    if (all[0].nFileIndexLow != all[1].nFileIndexLow || all[0].nFileIndexHigh != all[1].nFileIndexHigh)
        report("the stream has another ID");

    if (all[1].nFileSizeLow != 6 || all[1].dwFileAttributes != FILE_ATTRIBUTE_HIDDEN || all[1].nNumberOfLinks != 1)
        report("size %lu, attributes %lx, %lu links", all[1].nFileSizeLow, all[1].dwFileAttributes,
               all[1].nNumberOfLinks);

    basic.FileAttributes = FILE_ATTRIBUTE_SYSTEM;

    if (!SetFileInformationByHandle(stream, FileBasicInfo, &basic, sizeof(basic)))
        report("setting attributes: error %lu", GetLastError());

    GetFileInformationByHandleEx(file, FileBasicInfo, &of_file, sizeof(of_file));

    if (of_file.FileAttributes != FILE_ATTRIBUTE_SYSTEM)
        report("set through the stream, the file's attributes are %lx", of_file.FileAttributes);

    GetFileInformationByHandleEx(stream, FileStandardInfo, &standard, sizeof(standard));

    if (standard.Directory || standard.DeletePending || standard.EndOfFile.QuadPart != 6)
        report("folder %d, to be deleted %d, size %lld", standard.Directory, standard.DeletePending,
               standard.EndOfFile.QuadPart);

    CloseHandle(stream);
    CloseHandle(file);
    SetFileAttributesW(get_path(L"whole"), FILE_ATTRIBUTE_NORMAL);

    // writing to a stream sets the archive attribute of the file
    make_file(L"whole:part", "other");

    if (GetFileAttributesW(get_path(L"whole")) != FILE_ATTRIBUTE_ARCHIVE)
        report("the attributes are %lx after the stream was written", GetFileAttributesW(get_path(L"whole")));

    DeleteFileW(get_path(L"whole"));

    CreateDirectoryW(get_path(L"whole folder"), NULL);
    make_file(L"whole folder:part", "stream");

    stream = open_file(L"whole folder:part", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);

    GetFileInformationByHandle(stream, &all[1]);
    GetFileInformationByHandleEx(stream, FileStandardInfo, &standard, sizeof(standard));

    if (all[1].dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY || standard.Directory)
        report("the stream of a folder: attributes %lx, folder %d", all[1].dwFileAttributes, standard.Directory);

    CloseHandle(stream);
    RemoveDirectoryW(get_path(L"whole folder"));
}

// Truncating a file deletes its streams as well.
void check_streams_of_an_emptied_file(void) {
    static const ULONG dispositions[] = { FILE_OVERWRITE, FILE_OVERWRITE_IF, FILE_SUPERSEDE };

    for (size_t i = 0; i < ARRAYSIZE(dispositions); i++) {
        HANDLE h, stream;

        make_file(L"emptied", "file");
        make_file(L"emptied:stream", "stream");

        h = create_allocated(L"emptied", 0, dispositions[i]);

        CloseHandle(h);

        if (exists(L"emptied:stream"))
            report("the stream is still there after %lu", dispositions[i]);

        // including one that somebody has open
        make_file(L"emptied:stream", "stream");

        stream = open_file(L"emptied:stream", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
        h = create_allocated(L"emptied", 0, dispositions[i]);

        if (exists(L"emptied:stream"))
            report("the open stream is still there after %lu", dispositions[i]);

        CloseHandle(h);
        CloseHandle(stream);

        if (exists(L"emptied:stream"))
            report("the stream that was open is still there after %lu", dispositions[i]);

        DeleteFileW(get_path(L"emptied"));
    }
}

// If a file has a stream that's too large for the filesystem, copying it returns an error saying
// so, rather than that the disk is full.
void check_copy_with_a_large_stream(void) {
    wchar_t from[MAX_PATH], stream[MAX_PATH + 8];
    static char data[200000];
    DWORD n;
    HANDLE h;

    GetTempPathW(MAX_PATH - 20, from);
    wcscat(from, L"large stream");
    swprintf(stream, ARRAYSIZE(stream), L"%ls:stream", from);

    for (DWORD size = 1000; size <= sizeof(data); size *= 14) {
        h = CreateFileW(stream, GENERIC_WRITE, SHARE_ALL, NULL, CREATE_ALWAYS, 0, NULL);

        if (!WriteFile(h, data, size, &n, NULL))
            report("making a file to copy: error %lu", GetLastError());

        CloseHandle(h);

        if (!CopyFileW(from, get_path(L"copy"), FALSE)) {
            if (GetLastError() != ERROR_FILE_TOO_LARGE || size == 1000)
                report("copying a file with a stream of %lu bytes: error %lu", size, GetLastError());

            continue;
        }

        h = CreateFileW(get_path(L"copy:stream"), GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

        if (h == INVALID_HANDLE_VALUE)
            report("the copy has no stream of %lu bytes", size);
        else if (GetFileSize(h, NULL) != size)
            report("the copy's stream has %lu bytes of %lu", GetFileSize(h, NULL), size);

        CloseHandle(h);
        DeleteFileW(get_path(L"copy"));
    }

    DeleteFileW(from);
}

static void expect_open(const wchar_t* name, DWORD access, DWORD share, DWORD error) {
    HANDLE h = CreateFileW(get_path(name), access, share, NULL, OPEN_EXISTING, 0, NULL);
    DWORD got = h == INVALID_HANDLE_VALUE ? GetLastError() : 0;

    if (got != error)
        report("opening %ls (%lx, %lx): error %lu instead of %lu", name, access, share, got, error);

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);
}

void check_sharing_of_streams(void) {
    HANDLE h;

    make_file(L"shared", "file");
    make_file(L"shared:a", "a");
    make_file(L"shared:b", "b");

    h = open_file(L"shared:a", GENERIC_READ | GENERIC_WRITE, 0, OPEN_EXISTING, 0);

    expect_open(L"shared:a", GENERIC_READ, SHARE_ALL, ERROR_SHARING_VIOLATION);
    expect_open(L"shared:a", FILE_READ_ATTRIBUTES, SHARE_ALL, 0);
    expect_open(L"shared:b", GENERIC_READ | GENERIC_WRITE | DELETE, 0, 0);
    expect_open(L"shared", GENERIC_READ | GENERIC_WRITE, 0, 0);
    expect_open(L"shared", DELETE, SHARE_ALL, ERROR_SHARING_VIOLATION);
    CloseHandle(h);

    h = open_file(L"shared", DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    expect_open(L"shared:a", GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, ERROR_SHARING_VIOLATION);
    expect_open(L"shared:a", FILE_READ_ATTRIBUTES, FILE_SHARE_READ, 0);
    expect_open(L"shared:a", GENERIC_READ, SHARE_ALL, 0);
    CloseHandle(h);

    h = open_file(L"shared:a", DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    expect_open(L"shared", GENERIC_READ, FILE_SHARE_READ, 0);
    expect_open(L"shared:b", GENERIC_READ, FILE_SHARE_READ, 0);
    CloseHandle(h);
    DeleteFileW(get_path(L"shared"));
}

static void expect_rename(const wchar_t* from, const wchar_t* to, bool replace, NTSTATUS expected) {
    HANDLE h = open_file(from, DELETE | GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    NTSTATUS status = set_name(h, NT_RENAME, to, replace);

    if (status != expected)
        report("%ls to %ls%s: %08lx instead of %08lx", from, to, replace ? ", replacing it" : "", status, expected);

    if (status >= 0 && _wcsicmp(from + 5, to) && !is_told_name(h, to))
        report("%ls to %ls: the handle tells another name", from, to);

    CloseHandle(h);
}

void check_streams_renamed(void) {
    make_file(L"named", "file");
    make_file(L"named:a", "contents of a");
    make_file(L"named:full", "x");
    make_file(L"named:empty", "x");
    CloseHandle(open_file(L"named:empty", GENERIC_WRITE, SHARE_ALL, TRUNCATE_EXISTING, 0));

    expect_rename(L"named:a", L":full", false, 0xC0000035);
    expect_rename(L"named:a", L":full", true, 0xC000000D);
    expect_rename(L"named:a", L":empty", false, 0xC0000035);
    expect_rename(L"named:a", L":empty", true, 0);
    expect_rename(L"named:empty", L":b", false, 0);
    expect_rename(L"named:b", L":B", false, 0); // and nothing changes
    expect_rename(L"named:b", L":", false, 0xC000000D);
    expect_rename(L"named:b", L":x:", false, 0xC000000D);
    expect_rename(L"named:b", L":x:$OTHER", false, 0xC0000024);

    if (!has_content(L"named:b", "contents of a"))
        report("the stream has other contents under its last name");

    if (exists(L"named:a") || exists(L"named:empty"))
        report("the stream is there under an old name as well");

    // the file itself can't be renamed using a stream's handle
    expect_rename(L"named:b", L"named anew", false, 0xC000000D);
    DeleteFileW(get_path(L"named"));
}

// The data of a file can be turned into a stream, after which the file is empty.
void check_data_made_a_stream(void) {
    make_file(L"data", "file");
    expect_rename(L"data", L":stream", false, 0);

    if (!has_content(L"data:stream", "file") || !has_content(L"data", ""))
        report("the file's data didn't become a stream");

    DeleteFileW(get_path(L"data"));
}

// If a file is renamed, the handles for its streams stay valid, and it can be deleted using the new
// name.
void check_file_renamed_with_an_open_stream(void) {
    HANDLE file, stream;

    make_file(L"moves", "file");
    make_file(L"moves:stream", "stream");

    stream = open_file(L"moves:stream", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);
    file = open_file(L"moves", DELETE, SHARE_ALL, OPEN_EXISTING, 0);

    if (!rename_to(file, L"has moved", 0))
        report("renaming the file: error %lu", GetLastError());

    CloseHandle(file);

    if (!is_told_name(stream, L"\\has moved:stream"))
        report("the stream's handle tells another name");

    write_at(stream, 0, "STREAM", 6);

    if (!DeleteFileW(get_path(L"has moved")))
        report("deleting the file: error %lu", GetLastError());

    if (!has_at(stream, 0, "STREAM", 6))
        report("the open stream has other contents after its file was deleted");

    CloseHandle(stream);

    if (exists(L"has moved") || exists(L"has moved:stream"))
        report("it's still there");
}

// Streams can be mapped like files, and the view shows what others have written.
void check_mapped_stream(void) {
    HANDLE h, mapping;
    char* view;

    make_file(L"mapped", "file");
    make_file(L"mapped:stream", "0123456789");

    h = open_file(L"mapped:stream", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);

    mapping = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 2000, NULL);
    view = mapping ? MapViewOfFile(mapping, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view) {
        report("mapping it: error %lu", GetLastError());
        CloseHandle(h);

        return;
    }

    if (memcmp(view, "0123456789\0\0", 12))
        report("the view shows something else");

    write_at(h, 2, "xy", 2);

    if (memcmp(view, "01xy456789", 10))
        report("the view doesn't show what was written");

    view[0] = 'z';
    view[1500] = 'z';

    if (!has_at(h, 0, "z1xy", 4) || !has_at(h, 1500, "z", 1))
        report("what was written to the view isn't read");

    UnmapViewOfFile(view);
    CloseHandle(mapping);

    if (GetFileSize(h, NULL) != 2000)
        report("its size is %lu instead of 2000", GetFileSize(h, NULL));

    set_size(h, 3);
    CloseHandle(h);

    if (!has_content(L"mapped:stream", "z1x"))
        report("it has other contents after it was cut");

    DeleteFileW(get_path(L"mapped"));
}
