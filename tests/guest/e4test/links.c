// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "e4test.h"

typedef struct {
    uint64_t file;
    DWORD links;
} identity;

static identity identify(const wchar_t* path) {
    HANDLE h = open_file(path, FILE_READ_ATTRIBUTES, SHARE_ALL, OPEN_EXISTING, 0);
    BY_HANDLE_FILE_INFORMATION info;

    if (!GetFileInformationByHandle(h, &info))
        die("GetFileInformationByHandle");

    CloseHandle(h);

    return (identity){ (uint64_t)info.nFileIndexHigh << 32 | info.nFileIndexLow, info.nNumberOfLinks };
}

static void check_hard_links(const wchar_t* dir) {
    wchar_t first[PATH_SIZE], second[PATH_SIZE], renamed[PATH_SIZE];
    identity a, b;

    join(first, dir, L"base.txt");
    join(second, dir, L"hard1.txt");
    join(renamed, dir, L"base_renamed.txt");
    write_text(first, "base-content", 0);

    if (!CreateHardLinkW(second, first, NULL))
        die("CreateHardLinkW");

    a = identify(first);
    b = identify(second);

    if (a.file != b.file || a.links != 2)
        fail("hard link info mismatch links=%lu", a.links);

    if (!MoveFileW(first, renamed))
        die("rename hard link");

    expect_text(second, "base-content", 0);

    if (!DeleteFileW(renamed))
        die("delete renamed link");

    b = identify(second);

    if (b.links != 1)
        fail("links after delete=%lu want 1", b.links);

    expect_text(second, "base-content", 0);
}

static void make_symlink(const wchar_t* dir, const wchar_t* name, const wchar_t* target) {
    wchar_t path[PATH_SIZE];

    if (!CreateSymbolicLinkW(join(path, dir, name), target, 0))
        fail("CreateSymbolicLinkW %ls: win32=%lu", name, GetLastError());
}

// Creates a symlink in the same way as WSL.
static void make_lx_symlink(const wchar_t* path, const char* target) {
    struct {
        ULONG tag;
        USHORT length, reserved;
        ULONG version;
        char target[64];
    } request = { .tag = 0xA000001D /* IO_REPARSE_TAG_LX_SYMLINK */, .version = 2 };

    HANDLE h = open_file(path, GENERIC_READ | GENERIC_WRITE, 0, CREATE_ALWAYS, FILE_FLAG_OPEN_REPARSE_POINT);
    size_t length = strlen(target);
    DWORD ret;

    request.length = (USHORT)(sizeof(request.version) + length);

    memcpy(request.target, target, length);

    if (!DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, &request, (DWORD)(12 + length), NULL, 0, &ret, NULL))
        die("FSCTL_SET_REPARSE_POINT LX");

    CloseHandle(h);
}

int run_links(int argc, wchar_t** argv) {
    const wchar_t* dir = argv[0];
    wchar_t path[PATH_SIZE];

    check_hard_links(dir);
    make_symlink(dir, L"sym_rel", L"hard1.txt");
    expect_text(join(path, dir, L"sym_rel"), "base-content", 0);
    make_symlink(dir, L"sym_drv", L"C:\\Windows\\win.ini"); // /mnt/c/Windows/win.ini on Linux
    // targets of more than 60 bytes are stored in a block of their own
    make_symlink(dir, L"sym_slow",
                 L"a\\b\\c\\d\\e\\f\\g\\h\\i\\j\\k\\l\\m\\n\\o\\p\\q\\r\\s\\t\\u\\v\\w\\x\\y\\z\\"
                 L"long_target_name_beyond_60_bytes.txt");

    make_lx_symlink(join(path, dir, L"sym_lx"), "/usr/local/bin/example");
    printf("LINKS_OK\n");

    return 0;
}
