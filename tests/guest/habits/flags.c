// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// The attributes of files (hidden, system, ...), and what Windows is told that they take.

#include "habits.h"

#define HIDDEN FILE_ATTRIBUTE_HIDDEN
#define SYSTEM FILE_ATTRIBUTE_SYSTEM
#define ARCHIVE FILE_ATTRIBUTE_ARCHIVE
#define READONLY FILE_ATTRIBUTE_READONLY
#define NORMAL FILE_ATTRIBUTE_NORMAL
#define FOLDER FILE_ATTRIBUTE_DIRECTORY
#define TEMPORARY FILE_ATTRIBUTE_TEMPORARY
#define OFFLINE FILE_ATTRIBUTE_OFFLINE
#define SPARSE FILE_ATTRIBUTE_SPARSE_FILE
#define NOT_INDEXED FILE_ATTRIBUTE_NOT_CONTENT_INDEXED
#define PINNED 0x00080000

// The attributes by name, by handle and in a listing must be the same.
static void expect_flags(const wchar_t* name, DWORD want, const char* when) {
    DWORD by_name = GetFileAttributesW(get_path(name));
    WIN32_FIND_DATAW listed = { 0 };
    FILE_BASIC_INFO by_handle = { 0 };
    HANDLE h = FindFirstFileW(get_path(name), &listed);

    if (h != INVALID_HANDLE_VALUE)
        FindClose(h);

    h = open_file(name, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);

    GetFileInformationByHandleEx(h, FileBasicInfo, &by_handle, sizeof(by_handle));
    CloseHandle(h);

    if (by_name != want || listed.dwFileAttributes != want || by_handle.FileAttributes != want)
        report("%s %ls has %lx (listed: %lx, by handle: %lx), not %lx", when, name, by_name, listed.dwFileAttributes,
               by_handle.FileAttributes, want);
}

static void give_flags(const wchar_t* name, DWORD flags) {
    if (!SetFileAttributesW(get_path(name), flags))
        report("giving %ls %lx: error %lu", name, flags, GetLastError());
}

void check_attributes_kept(void) {
    static const DWORD of_files[] = { HIDDEN, SYSTEM, HIDDEN | SYSTEM | ARCHIVE, NOT_INDEXED | ARCHIVE, TEMPORARY, OFFLINE | ARCHIVE,
                                      READONLY, READONLY | HIDDEN | ARCHIVE, PINNED | ARCHIVE, ARCHIVE, NORMAL };
    static const DWORD of_folders[] = { HIDDEN, SYSTEM, HIDDEN | SYSTEM, READONLY, NOT_INDEXED, ARCHIVE };

    make_file(L"flags", "x");
    expect_flags(L"flags", ARCHIVE, "a new file");

    for (size_t i = 0; i < ARRAYSIZE(of_files); i++) {
        give_flags(L"flags", of_files[i]);
        expect_flags(L"flags", of_files[i], "after a change");
    }

    give_flags(L"flags", HIDDEN);
    MoveFileW(get_path(L"flags"), get_path(L"moved flags"));
    expect_flags(L"moved flags", HIDDEN | ARCHIVE, "renamed");
    DeleteFileW(get_path(L"moved flags"));

    CreateDirectoryW(get_path(L"flagged"), NULL);
    expect_flags(L"flagged", FOLDER, "a new folder");

    for (size_t i = 0; i < ARRAYSIZE(of_folders); i++) {
        give_flags(L"flagged", of_folders[i]);
        expect_flags(L"flagged", of_folders[i] | FOLDER, "after a change");
    }

    give_flags(L"flagged", NORMAL);
    expect_flags(L"flagged", FOLDER, "after all were taken away");
    make_file(L"flagged\\inside", "x"); // a "read-only" folder isn't one
    give_flags(L"flagged", READONLY);
    make_file(L"flagged\\inside too", "x");
    DeleteFileW(get_path(L"flagged\\inside"));
    DeleteFileW(get_path(L"flagged\\inside too"));

    if (RemoveDirectoryW(get_path(L"flagged")))
        report("a read-only folder was removed");

    give_flags(L"flagged", NORMAL);

    if (!RemoveDirectoryW(get_path(L"flagged")))
        report("removing the folder: error %lu", GetLastError());
}

static void make_with(const wchar_t* name, DWORD disposition, DWORD flags) {
    HANDLE h = open_file(name, GENERIC_WRITE, SHARE_ALL, disposition, flags);

    CloseHandle(h);
}

// What CreateFile is given: to a new file and to one that's overwritten.
void check_attributes_from_the_start(void) {
    IO_STATUS_BLOCK iosb;
    FILE_BASIC_INFO own = { .FileAttributes = HIDDEN };
    HANDLE h;

    // (whether it's indexed isn't for its maker to say)
    make_with(L"begun", CREATE_NEW, HIDDEN | NOT_INDEXED);
    expect_flags(L"begun", HIDDEN | ARCHIVE, "a new file");
    make_with(L"begun", CREATE_ALWAYS, HIDDEN | SYSTEM);
    expect_flags(L"begun", HIDDEN | SYSTEM | ARCHIVE, "overwritten");
    DeleteFileW(get_path(L"begun"));

    make_with(L"begun", CREATE_NEW, OFFLINE | TEMPORARY);
    expect_flags(L"begun", OFFLINE | TEMPORARY | ARCHIVE, "a new file");
    DeleteFileW(get_path(L"begun"));

    // what a folder says about the index goes for what is made in it, the rest doesn't
    CreateDirectoryW(get_path(L"apart"), NULL);
    give_flags(L"apart", HIDDEN | NOT_INDEXED | READONLY);
    make_with(L"apart\\file", CREATE_NEW, 0);
    expect_flags(L"apart\\file", ARCHIVE | NOT_INDEXED, "a new file");
    CreateDirectoryW(get_path(L"apart\\folder"), NULL);
    expect_flags(L"apart\\folder", FOLDER | NOT_INDEXED, "a new folder");
    DeleteFileW(get_path(L"apart\\file"));
    RemoveDirectoryW(get_path(L"apart\\folder"));
    give_flags(L"apart", NORMAL);
    RemoveDirectoryW(get_path(L"apart"));

    make_with(L"plain", CREATE_NEW, NORMAL);
    expect_flags(L"plain", ARCHIVE, "a new file");

    // what is written to is to be archived again
    give_flags(L"plain", HIDDEN);
    h = open_file(L"plain", GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);
    write_at(h, 0, "x", 1);
    CloseHandle(h);
    expect_flags(L"plain", HIDDEN | ARCHIVE, "written to");

    // unless the program itself has given it others
    h = open_file(L"plain", GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);
    write_at(h, 0, "x", 1);
    SetFileInformationByHandle(h, FileBasicInfo, &own, sizeof(own));
    CloseHandle(h);
    expect_flags(L"plain", HIDDEN, "written to and changed");
    DeleteFileW(get_path(L"plain"));

    // (0 leaves them as they are)
    make_with(L"plain", CREATE_NEW, SYSTEM);
    own.FileAttributes = 0;
    h = open_file(L"plain", FILE_WRITE_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);

    if (NtSetInformationFile(h, &iosb, &own, sizeof(own), (FILE_INFORMATION_CLASS)4) < 0)
        report("setting nothing failed");

    CloseHandle(h);
    expect_flags(L"plain", SYSTEM | ARCHIVE, "after setting nothing");
    DeleteFileW(get_path(L"plain"));
}

// Linux hides names with a dot in front, and WinExt4 shows them so: but whoever wants to see one can.
void check_names_with_a_dot(void) {
    make_file(L".dotted", "x");
    make_file(L".dotted", "y"); // (it isn't hidden in a way that keeps others from overwriting it)

    give_flags(L".dotted", ARCHIVE);
    expect_flags(L".dotted", ARCHIVE, "shown");
    give_flags(L".dotted", HIDDEN | ARCHIVE);
    expect_flags(L".dotted", HIDDEN | ARCHIVE, "hidden");
    give_flags(L".dotted", NORMAL);
    expect_flags(L".dotted", NORMAL, "without any");
    DeleteFileW(get_path(L".dotted"));
}

typedef struct {
    LONGLONG size, space, compressed;
} sizes;

static sizes get_sizes(HANDLE h) {
    FILE_STANDARD_INFO standard = { 0 };
    FILE_COMPRESSION_INFO compression = { 0 };

    GetFileInformationByHandleEx(h, FileStandardInfo, &standard, sizeof(standard));
    GetFileInformationByHandleEx(h, FileCompressionInfo, &compression, sizeof(compression));

    return (sizes){ standard.EndOfFile.QuadPart, standard.AllocationSize.QuadPart, compression.CompressedFileSize.QuadPart };
}

static void expect_sizes(HANDLE h, sizes want, const char* what) {
    sizes got = get_sizes(h);

    if (got.size != want.size || got.space != want.space || got.compressed != want.compressed)
        report("%s has %lld bytes, takes %lld and %lld compressed, not %lld, %lld and %lld", what, got.size, got.space,
               got.compressed, want.size, want.space, want.compressed);
}

// The space a file takes: Explorer shows it as its size on the disk.
void check_sizes_told(void) {
    HANDLE h = open_file(L"large", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    FILE_ALLOCATION_INFO space = { .AllocationSize.QuadPart = 10 * MB };
    WIN32_FIND_DATAW listed;
    static char data[8192];
    DWORD high = 0, low;

    set_size(h, 20 * MB);
    expect_sizes(h, (sizes){ 20 * MB, 20 * MB, 20 * MB }, "a file made longer");
    CloseHandle(h);

    h = open_file(L"large", GENERIC_READ, SHARE_ALL, OPEN_EXISTING, 0);
    expect_sizes(h, (sizes){ 20 * MB, 20 * MB, 20 * MB }, "opened again, it");
    CloseHandle(h);
    low = GetCompressedFileSizeW(get_path(L"large"), &high);

    if (low != 20 * MB)
        report("GetCompressedFileSize says %lu", low);

    DeleteFileW(get_path(L"large"));

    h = open_file(L"reserved", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);

    SetFileInformationByHandle(h, FileAllocationInfo, &space, sizeof(space));
    memset(data, 'x', sizeof(data));
    write_at(h, 0, data, sizeof(data));
    expect_sizes(h, (sizes){ 8192, 10 * MB, 8192 }, "a file with space reserved");
    set_size(h, 4096);
    expect_sizes(h, (sizes){ 4096, 4096, 4096 }, "cut, it");
    CloseHandle(h);
    DeleteFileW(get_path(L"reserved"));

    if (CreateSymbolicLinkW(get_path(L"pointer"), L"some file with a name", 0)) {
        h = FindFirstFileW(get_path(L"pointer"), &listed);
        FindClose(h);

        if (listed.nFileSizeLow || !(listed.dwFileAttributes & FILE_ATTRIBUTE_REPARSE_POINT))
            report("a link has %lu bytes and attributes %lx", listed.nFileSizeLow, listed.dwFileAttributes);

        DeleteFileW(get_path(L"pointer"));
    }
}

void check_sparse_flag(void) {
    HANDLE h = open_file(L"sparse", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, CREATE_ALWAYS, 0);
    FILE_SET_SPARSE_BUFFER no = { 0 };
    sizes got;
    DWORD n;

    if (!DeviceIoControl(h, FSCTL_SET_SPARSE, NULL, 0, NULL, 0, &n, NULL))
        report("FSCTL_SET_SPARSE: error %lu", GetLastError());

    set_size(h, 20 * MB);
    write_at(h, 10 * MB, "x", 1);
    FlushFileBuffers(h);
    CloseHandle(h);
    expect_flags(L"sparse", SPARSE | ARCHIVE, "made sparse");
    give_flags(L"sparse", HIDDEN);
    expect_flags(L"sparse", SPARSE | HIDDEN, "made sparse and hidden");

    h = open_file(L"sparse", GENERIC_READ | GENERIC_WRITE, SHARE_ALL, OPEN_EXISTING, 0);
    got = get_sizes(h);

    if (got.size != 20 * MB || got.space > MB || got.compressed > MB || !got.space || !got.compressed)
        report("it has %lld bytes, takes %lld and %lld compressed", got.size, got.space, got.compressed);

    if (!DeviceIoControl(h, FSCTL_SET_SPARSE, &no, sizeof(no), NULL, 0, &n, NULL))
        report("taking the flag away: error %lu", GetLastError());

    CloseHandle(h);
    expect_flags(L"sparse", HIDDEN, "not sparse any more");
    DeleteFileW(get_path(L"sparse"));
}
