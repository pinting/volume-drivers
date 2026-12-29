// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "e4test.h"

static HANDLE open_dir(const wchar_t* path, DWORD access) {
    return open_file(path, access, FILE_SHARE_READ | FILE_SHARE_WRITE, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS);
}

static void expect_case_sensitive(HANDLE dir, ULONG want, const char* what) {
    ULONG flags = 99;
    IO_STATUS_BLOCK iosb;

    check(NtQueryInformationFile(dir, &iosb, &flags, sizeof(flags), INFO_CASE_SENSITIVE),
          "FileCaseSensitiveInformation");

    if (flags != want)
        fail("%s: case sensitive %lu, not %lu", what, flags, want);
}

static NTSTATUS set_case_sensitive(HANDLE dir, ULONG flags) {
    IO_STATUS_BLOCK iosb;

    return NtSetInformationFile(dir, &iosb, &flags, sizeof(flags), INFO_CASE_SENSITIVE);
}

// Checks a directory created on Linux with +F. Names can be found in any case, and there can't be
// two that only differ in case.
static void check_linux_made(const wchar_t* dir) {
    wchar_t path[PATH_SIZE];
    HANDLE h;

    expect_text(join(path, dir, L"hello.txt"), "hi", FILE_FLAG_POSIX_SEMANTICS);
    expect_text(join(path, dir, L"strasse"), "s", FILE_FLAG_POSIX_SEMANTICS);
    expect_text(join(path, dir, L"école"), "e", FILE_FLAG_POSIX_SEMANTICS);

    h = CreateFileW(join(path, dir, L"HELLO.TXT"), GENERIC_WRITE, 0, NULL, CREATE_NEW, FILE_FLAG_POSIX_SEMANTICS, NULL);

    if (h != INVALID_HANDLE_VALUE || GetLastError() != ERROR_FILE_EXISTS)
        fail("a duplicate HELLO.TXT: win32=%lu", h == INVALID_HANDLE_VALUE ? GetLastError() : 0);

    h = open_dir(dir, FILE_READ_ATTRIBUTES);

    expect_case_sensitive(h, 0, "cf");
    CloseHandle(h);
}

// Checks that a new directory can be made case-insensitive as long as it's empty.
static void check_own(const wchar_t* dir) {
    wchar_t path[PATH_SIZE];
    HANDLE h;

    if (!CreateDirectoryW(dir, NULL))
        die("CreateDirectory win_cf");

    h = open_dir(dir, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | DELETE);

    expect_case_sensitive(h, 1, "win_cf at first");
    check(set_case_sensitive(h, 0), "set win_cf case-insensitive");
    expect_case_sensitive(h, 0, "win_cf after it was set");
    write_text(join(path, dir, L"FooBar.txt"), "cfdata", FILE_FLAG_POSIX_SEMANTICS);
    expect_text(join(path, dir, L"foobar.txt"), "cfdata", FILE_FLAG_POSIX_SEMANTICS);

    if (set_case_sensitive(h, 1) >= 0)
        fail("toggled casefold on non-empty dir");

    CloseHandle(h);
}

int run_casefold(int argc, wchar_t** argv) {
    wchar_t path[PATH_SIZE];

    check_linux_made(join(path, argv[0], L"cf"));
    check_own(join(path, argv[0], L"win_cf"));
    printf("CASEFOLD_OK\n");

    return 0;
}
