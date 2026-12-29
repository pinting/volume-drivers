// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "e4test.h"

typedef struct {
    ULONG next;
    UCHAR flags, name_length;
    USHORT value_length;
    CHAR name[1]; // null-terminated, followed by the value
} full_ea;

typedef struct {
    ULONG next;
    UCHAR name_length;
    CHAR name[1];
} ea_name;

// Sets an attribute, or deletes it if len is 0.
void set_ea(HANDLE h, const char* name, const void* value, USHORT len) {
    size_t name_length = strlen(name), size = offsetof(full_ea, name) + name_length + 1 + len;
    full_ea* ea = calloc(1, size);
    IO_STATUS_BLOCK iosb;

    ea->name_length = (UCHAR)name_length;
    ea->value_length = len;

    memcpy(ea->name, name, name_length + 1);

    if (len)
        memcpy(ea->name + name_length + 1, value, len);

    check(NtSetEaFile(h, &iosb, ea, (ULONG)size), "NtSetEaFile");
    free(ea);
}

// Fails unless the attribute has this value. If len is 0, fails if the attribute exists.
static void expect_ea(HANDLE h, const char* name, const void* want, USHORT len) {
    size_t name_length = strlen(name), name_size = offsetof(ea_name, name) + name_length + 1;
    size_t size = offsetof(full_ea, name) + name_length + 1 + 65536;
    ea_name* asked = calloc(1, name_size);
    full_ea* got = calloc(1, size);
    IO_STATUS_BLOCK iosb;

    asked->name_length = (UCHAR)name_length;

    memcpy(asked->name, name, name_length + 1);
    check(NtQueryEaFile(h, &iosb, got, (ULONG)size, TRUE, asked, (ULONG)name_size, NULL, TRUE), "NtQueryEaFile");

    if (got->value_length != len || (len && memcmp(got->name + got->name_length + 1, want, len)))
        fail("the attribute %s: %u bytes, or others than the %u that it should have", name, got->value_length, len);

    free(asked);
    free(got);
}

static void check_large(HANDLE h) {
    uint8_t* value = malloc(48000);

    fill_pattern(value, 48000, 99);
    set_ea(h, "largeval", value, 48000);
    expect_ea(h, "largeval", value, 48000);
    free(value);
}

// The owner and mode that WSL stores in extended attributes are those of the inode.
static void check_linux_metadata(HANDLE h) {
    ULONG uid = 1234, gid = 5678, mode = 0100751;

    set_ea(h, "$LXUID", &uid, sizeof(uid));
    set_ea(h, "$LXGID", &gid, sizeof(gid));
    set_ea(h, "$LXMOD", &mode, sizeof(mode));
    expect_ea(h, "$LXUID", &uid, sizeof(uid));
    expect_ea(h, "$LXGID", &gid, sizeof(gid));
    expect_ea(h, "$LXMOD", &mode, sizeof(mode));
}

// Linux has made two files share a block of attributes. Changing those of one file mustn't affect
// the other.
static void check_shared_block(const wchar_t* dir) {
    wchar_t path[PATH_SIZE];
    HANDLE h;

    if (GetFileAttributesW(join(path, dir, L"shared1")) == INVALID_FILE_ATTRIBUTES)
        return;

    h = open_file(path, FILE_READ_EA | FILE_WRITE_EA, FILE_SHARE_READ, OPEN_EXISTING, 0);

    set_ea(h, "cow", "modified", 8);
    CloseHandle(h);

    h = open_file(join(path, dir, L"shared2"), FILE_READ_EA, FILE_SHARE_READ, OPEN_EXISTING, 0);

    expect_ea(h, "cow", NULL, 0);
    CloseHandle(h);
}

int run_xattrs(int argc, wchar_t** argv) {
    wchar_t path[PATH_SIZE];
    uint8_t value[300];
    HANDLE h = open_file(join(path, argv[0], L"ea_file.txt"),
                         GENERIC_READ | GENERIC_WRITE | FILE_READ_EA | FILE_WRITE_EA, 0, CREATE_ALWAYS, 0);

    fill_pattern(value, sizeof(value), 55);
    set_ea(h, "alpha", "hello", 5);
    set_ea(h, "beta", value, sizeof(value));
    expect_ea(h, "alpha", "hello", 5);
    expect_ea(h, "beta", value, sizeof(value));
    set_ea(h, "alpha", "world!", 6);
    set_ea(h, "beta", NULL, 0);
    expect_ea(h, "alpha", "world!", 6);
    expect_ea(h, "beta", NULL, 0);

    if (argc >= 2 && !wcscmp(argv[1], L"big"))
        check_large(h);

    check_linux_metadata(h);
    CloseHandle(h);
    check_shared_block(argv[0]);
    printf("XATTRS_OK\n");

    return 0;
}
