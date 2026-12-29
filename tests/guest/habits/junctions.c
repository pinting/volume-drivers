// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Checks for junctions, directory symlinks, and programs' own reparse points.

#include "habits.h"

#define DATA_MAX 3000
#define OWN_TAG 0x00001234 // unused tag; those that don't belong to Microsoft need a GUID
#define HEADER 8

typedef struct {
    ULONG tag;
    USHORT length, reserved;
    union {
        struct {
            USHORT target, target_length, shown, shown_length;
            WCHAR text[600];
        } junction;
        struct {
            GUID id;
            BYTE data[DATA_MAX];
        } own;
        BYTE bytes[16384 - HEADER];
    };
} reparse;

static HANDLE open_itself(const wchar_t* name, DWORD access) {
    return open_file(name, access, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT | FILE_FLAG_BACKUP_SEMANTICS);
}

static DWORD request(const wchar_t* name, DWORD code, const reparse* data, DWORD len) {
    HANDLE h = open_itself(name, GENERIC_WRITE);
    DWORD n, error = DeviceIoControl(h, code, (void*)data, len, NULL, 0, &n, NULL) ? 0 : GetLastError();

    CloseHandle(h);

    return error;
}

static DWORD read_reparse(const wchar_t* name, reparse* data) {
    HANDLE h = open_itself(name, FILE_READ_ATTRIBUTES);
    DWORD n = 0;

    memset(data, 0, sizeof(*data));

    if (!DeviceIoControl(h, FSCTL_GET_REPARSE_POINT, NULL, 0, data, sizeof(*data), &n, NULL))
        report("reading the reparse point of %ls: error %lu", name, GetLastError());

    CloseHandle(h);

    return n;
}

static void expect_error(const char* what, DWORD error, DWORD expected) {
    if (error != expected)
        report("%s: error %lu instead of %lu", what, error, expected);
}

// Checks the attributes both in the directory listing and in the file itself.
static void expect_attributes(const wchar_t* name, DWORD attributes, DWORD tag) {
    WIN32_FIND_DATAW found = { 0 };
    FILE_ATTRIBUTE_TAG_INFO info = { 0 };
    FILE_STANDARD_INFO standard = { 0 };
    HANDLE h = FindFirstFileW(get_path(name), &found);

    FindClose(h);

    if (found.dwFileAttributes != attributes || found.dwReserved0 != tag)
        report("%ls is listed with attributes %lx, tag %lx", name, found.dwFileAttributes, found.dwReserved0);

    if (GetFileAttributesW(get_path(name)) != attributes)
        report("%ls has attributes %lx instead of %lx", name, GetFileAttributesW(get_path(name)), attributes);

    h = open_itself(name, FILE_READ_ATTRIBUTES);

    GetFileInformationByHandleEx(h, FileAttributeTagInfo, &info, sizeof(info));
    GetFileInformationByHandleEx(h, FileStandardInfo, &standard, sizeof(standard));
    CloseHandle(h);

    if (info.FileAttributes != attributes || info.ReparseTag != tag)
        report("%ls says attributes %lx, tag %lx", name, info.FileAttributes, info.ReparseTag);

    if (standard.Directory != !!(attributes & FILE_ATTRIBUTE_DIRECTORY))
        report("%ls says it's a folder: %d", name, standard.Directory);
}

static DWORD fill_junction(reparse* data, const wchar_t* to) {
    memset(data, 0, sizeof(*data));

    data->tag = IO_REPARSE_TAG_MOUNT_POINT;

    swprintf(data->junction.text, 600, L"\\??\\%ls", get_path(to));

    data->junction.target_length = (USHORT)(wcslen(data->junction.text) * sizeof(WCHAR));
    data->junction.shown = data->junction.target_length + sizeof(WCHAR);
    data->junction.shown_length = data->junction.target_length - 4 * sizeof(WCHAR);

    wcscpy(data->junction.text + data->junction.shown / sizeof(WCHAR), get_path(to));

    data->length = data->junction.shown + data->junction.shown_length + sizeof(WCHAR) + 8;

    return HEADER + data->length;
}

void check_junctions(void) {
    static reparse junction, got;
    const reparse none = { .tag = IO_REPARSE_TAG_MOUNT_POINT }, other = { .tag = IO_REPARSE_TAG_SYMLINK };
    DWORD len;

    CreateDirectoryW(get_path(L"led to"), NULL);
    CreateDirectoryW(get_path(L"junction"), NULL);
    make_file(L"led to\\file", "x");
    make_file(L"no folder", "");

    len = fill_junction(&junction, L"led to");

    expect_error("a file as a junction", request(L"no folder", FSCTL_SET_REPARSE_POINT, &junction, len), ERROR_DIRECTORY);
    expect_error("a full folder as one", request(L"led to", FSCTL_SET_REPARSE_POINT, &junction, len), ERROR_DIR_NOT_EMPTY);
    expect_error("with a length too large", request(L"junction", FSCTL_SET_REPARSE_POINT, &junction, len + 1),
                 ERROR_INVALID_REPARSE_DATA);
    expect_error("making it", request(L"junction", FSCTL_SET_REPARSE_POINT, &junction, len), 0);
    expect_error("making it again", request(L"junction", FSCTL_SET_REPARSE_POINT, &junction, len), 0);

    if (read_reparse(L"junction", &got) != len || memcmp(&got, &junction, len))
        report("it reads as something else than was set");

    expect_attributes(L"junction", FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT, IO_REPARSE_TAG_MOUNT_POINT);

    if (!has_content(L"junction\\file", "x"))
        report("the file isn't found through it");

    make_file(L"junction\\new", "new");

    if (!has_content(L"led to\\new", "new"))
        report("a file made through it isn't there");

    if (GetFileAttributesW(get_path(L"junction\\none")) != INVALID_FILE_ATTRIBUTES || GetLastError() != ERROR_FILE_NOT_FOUND)
        report("a file that isn't there: error %lu", GetLastError());

    expect_error("removing another tag", request(L"junction", FSCTL_DELETE_REPARSE_POINT, &other, HEADER),
                 ERROR_REPARSE_TAG_MISMATCH);
    expect_error("removing it with data", request(L"junction", FSCTL_DELETE_REPARSE_POINT, &junction, len),
                 ERROR_INVALID_REPARSE_DATA);
    expect_error("removing it", request(L"junction", FSCTL_DELETE_REPARSE_POINT, &none, HEADER), 0);
    expect_attributes(L"junction", FILE_ATTRIBUTE_DIRECTORY, 0);

    if (GetFileAttributesW(get_path(L"junction\\file")) != INVALID_FILE_ATTRIBUTES)
        report("no junction any more, it still leads there");

    expect_error("making it once more", request(L"junction", FSCTL_SET_REPARSE_POINT, &junction, len), 0);

    if (!RemoveDirectoryW(get_path(L"junction")))
        report("deleting it: error %lu", GetLastError());

    if (!has_content(L"led to\\file", "x"))
        report("the file is gone with the junction");

    DeleteFileW(get_path(L"no folder"));
    DeleteFileW(get_path(L"led to\\file"));
    DeleteFileW(get_path(L"led to\\new"));
    RemoveDirectoryW(get_path(L"led to"));
}

// cmd.exe can create one, and dir recognizes it.
void check_mklink(void) {
    wchar_t command[1024];

    CreateDirectoryW(get_path(L"mklink to"), NULL);
    make_file(L"mklink to\\file", "x");
    swprintf(command, 1024, L"cmd /c mklink /j \"%ls\" \"%ls\" 2>&1", get_path(L"mklink"), get_path(L"mklink to"));

    if (_wsystem(command))
        report("mklink /j failed");
    else if (!has_content(L"mklink\\file", "x"))
        report("the file isn't found through it");

    RemoveDirectoryW(get_path(L"mklink"));
    DeleteFileW(get_path(L"mklink to\\file"));
    RemoveDirectoryW(get_path(L"mklink to"));
}

// Programs can have their own type of reparse point. Windows doesn't open such a file unless the
// program is there, but you can get at its contents if you ask for the file itself.
void check_own_reparse_points(void) {
    static reparse own, got;
    reparse other = { 0 };
    const DWORD len = HEADER + sizeof(GUID) + DATA_MAX;
    HANDLE h;

    own.tag = OWN_TAG;
    own.length = DATA_MAX;
    own.own.id.Data1 = 0x12345678;
    memset(own.own.data, 0x5a, DATA_MAX);
    make_file(L"owned", "contents");

    expect_error("without a GUID", request(L"owned", FSCTL_SET_REPARSE_POINT, &own, HEADER + DATA_MAX),
                 ERROR_INVALID_REPARSE_DATA);
    expect_error("setting it", request(L"owned", FSCTL_SET_REPARSE_POINT, &own, len), 0);

    if (read_reparse(L"owned", &got) != len || memcmp(&got, &own, len))
        report("it reads as something else than was set");

    h = CreateFileW(get_path(L"owned"), GENERIC_READ, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (h != INVALID_HANDLE_VALUE || GetLastError() != ERROR_CANT_ACCESS_FILE)
        report("opening the file: error %lu", GetLastError());

    h = open_itself(L"owned", GENERIC_READ);

    if (!has_at(h, 0, "contents", 8))
        report("the file has other contents");

    CloseHandle(h);
    expect_attributes(L"owned", FILE_ATTRIBUTE_ARCHIVE | FILE_ATTRIBUTE_REPARSE_POINT, OWN_TAG);

    other = own;
    other.own.id.Data1++;

    expect_error("another's GUID", request(L"owned", FSCTL_SET_REPARSE_POINT, &other, len), ERROR_REPARSE_ATTRIBUTE_CONFLICT);

    other = own;
    other.tag++;

    expect_error("another tag", request(L"owned", FSCTL_SET_REPARSE_POINT, &other, len), ERROR_REPARSE_TAG_MISMATCH);

    own.length = 5;

    expect_error("changing it", request(L"owned", FSCTL_SET_REPARSE_POINT, &own, HEADER + sizeof(GUID) + 5), 0);

    if (read_reparse(L"owned", &got) != HEADER + sizeof(GUID) + 5)
        report("changed, it has another size");

    own.length = 0;

    expect_error("removing it", request(L"owned", FSCTL_DELETE_REPARSE_POINT, &own, HEADER + sizeof(GUID)), 0);

    if (!has_content(L"owned", "contents"))
        report("without it the file has other contents");

    DeleteFileW(get_path(L"owned"));
}

// A symlink knows whether it's for a file or a directory.
void check_links_to_folders(void) {
    DWORD error;

    CreateDirectoryW(get_path(L"target"), NULL);
    make_file(L"target\\file", "x");

    if (!CreateSymbolicLinkW(get_path(L"to folder"), L"target", SYMBOLIC_LINK_FLAG_DIRECTORY) ||
        !CreateSymbolicLinkW(get_path(L"to file"), L"target\\file", 0) ||
        !CreateSymbolicLinkW(get_path(L"to nothing"), L"nothing", SYMBOLIC_LINK_FLAG_DIRECTORY))
        report("making the links: error %lu", GetLastError());

    expect_attributes(L"to folder", FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT, IO_REPARSE_TAG_SYMLINK);
    expect_attributes(L"to nothing", FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT, IO_REPARSE_TAG_SYMLINK);
    expect_attributes(L"to file", FILE_ATTRIBUTE_ARCHIVE | FILE_ATTRIBUTE_REPARSE_POINT, IO_REPARSE_TAG_SYMLINK);

    if (!has_content(L"to folder\\file", "x") || !has_content(L"to file", "x"))
        report("the file isn't found through them");

    SetFileAttributesW(get_path(L"to folder"), FILE_ATTRIBUTE_HIDDEN);
    expect_attributes(L"to folder", FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT | FILE_ATTRIBUTE_HIDDEN,
                      IO_REPARSE_TAG_SYMLINK);

    if (DeleteFileW(get_path(L"to folder")))
        report("a link to a folder was deleted as a file");
    else if ((error = GetLastError()) != ERROR_ACCESS_DENIED)
        report("deleting a link to a folder as a file: error %lu", error);

    if (RemoveDirectoryW(get_path(L"to file")))
        report("a link to a file was deleted as a folder");
    else if ((error = GetLastError()) != ERROR_DIRECTORY)
        report("deleting a link to a file as a folder: error %lu", error);

    if (!RemoveDirectoryW(get_path(L"to folder")) || !RemoveDirectoryW(get_path(L"to nothing")) ||
        !DeleteFileW(get_path(L"to file")))
        report("deleting them: error %lu", GetLastError());

    if (!has_content(L"target\\file", "x"))
        report("the file is gone with the links");

    DeleteFileW(get_path(L"target\\file"));
    RemoveDirectoryW(get_path(L"target"));
}

// Links that lead to another volume, or start at the root, don't get changed.
void check_links_elsewhere(void) {
    static const wchar_t* const targets[] = { L"\\\\server\\share\\file", L"\\from\\the root", L"C:\\Windows\\win.ini",
                                              L"\\\\?\\Volume{12345678-0000-0000-0000-000000000000}\\x" };

    for (size_t i = 0; i < ARRAYSIZE(targets); i++) {
        wchar_t name[16];
        reparse got;
        const wchar_t* text = (const wchar_t*)&got.bytes[12];

        swprintf(name, 16, L"elsewhere%zu", i);

        if (!CreateSymbolicLinkW(get_path(name), targets[i], 0)) {
            report("making a link to %ls: error %lu", targets[i], GetLastError());

            continue;
        }

        read_reparse(name, &got);

        if (got.tag != IO_REPARSE_TAG_SYMLINK || got.junction.shown_length != wcslen(targets[i]) * sizeof(WCHAR) ||
            memcmp((const char*)text + got.junction.shown, targets[i], got.junction.shown_length))
            report("the link to %ls leads elsewhere", targets[i]);

        DeleteFileW(get_path(name));
    }
}
