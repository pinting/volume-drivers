// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests handles and names from before a change (test B27).

#include "btrtest.h"

static NTSTATUS set_ea(HANDLE h, const char* name) {
    struct { ULONG next; UCHAR flags, name_len; USHORT value_len; char text[32]; } ea = { 0 };
    IO_STATUS_BLOCK iosb;

    ea.name_len = (UCHAR)strlen(name);
    ea.value_len = 5;

    strcpy(ea.text, name);
    memcpy(ea.text + ea.name_len + 1, "value", 5);

    return NtSetEaFile(h, &iosb, &ea, sizeof(ea));
}

static void set_read_only(const wchar_t* path, bool on) {
    if (!SetFileAttributesW(path, FILE_ATTRIBUTE_DIRECTORY | (on ? FILE_ATTRIBUTE_READONLY : 0)))
        die("changing whether a subvolume is read-only");
}

// Once the outer subvolume is writable again, it has to be possible to rename and delete the inner
// one.
static void change_inner(const wchar_t* outer, const wchar_t* inner) {
    wchar_t file[32], renamed[24];
    NTSTATUS status;

    swprintf(file, 32, L"%ls\\file", inner); // the inner one isn't read-only itself
    put_text(file, "in the inner one");
    expect(text_is(file, "in the inner one"), "a file in the inner subvolume", 0);
    set_read_only(outer, false);

    status = rename_by_handle(inner, L"renamed");

    expect(status >= 0, "the subvolume renamed, now that it may be", status);
    swprintf(renamed, 24, L"%ls\\renamed", outer);
    swprintf(file, 32, L"%ls\\file", renamed);
    expect(DeleteFileW(file) && RemoveDirectoryW(renamed), "the subvolume deleted, now that it may be",
           (NTSTATUS)GetLastError());
}

// Checks that in a read-only subvolume you can't change attributes or names, even with a handle
// from before.
static void check_read_only(const wchar_t* root) {
    wchar_t outer[16], inner[24], file[32];
    NTSTATUS status;
    HANDLE h;

    swprintf(outer, 16, L"%lsouter", root);
    swprintf(inner, 24, L"%ls\\inner", outer);
    swprintf(file, 32, L"%ls\\file", outer);
    make_subvolume(root, L"outer");
    make_subvolume(outer, L"inner");
    put_text(file, "in the outer one");

    h = open_path(file, FILE_WRITE_EA | FILE_READ_EA | SYNCHRONIZE, OPEN_EXISTING);
    status = set_ea(h, "BEFORE");

    expect(status >= 0, "attributes in a subvolume that can be written to", status);
    set_read_only(outer, true);

    status = set_ea(h, "AFTER");

    expect(status == STATUS_ACCESS_DENIED, "attributes set in a read-only subvolume", status);
    CloseHandle(h);

    status = rename_by_handle(inner, L"renamed");

    expect(status == STATUS_ACCESS_DENIED, "a subvolume in a read-only one renamed", status);

    h = CreateFileW(inner, DELETE, SHARE_ALL, NULL, OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS |
                    FILE_FLAG_DELETE_ON_CLOSE, NULL);

    expect(h == INVALID_HANDLE_VALUE, "a subvolume in a read-only one opened to be deleted", 0);

    if (h != INVALID_HANDLE_VALUE)
        CloseHandle(h);

    expect(!RemoveDirectoryW(inner), "a subvolume in a read-only one deleted", 0);

    if (GetFileAttributesW(inner) != INVALID_FILE_ATTRIBUTES)
        change_inner(outer, inner);
    else
        set_read_only(outer, false);
}

// Checks that we refuse inode flags that are unknown, or for which setting the flag isn't enough
// (0x100000000 is fs-verity).
static void check_flags(const wchar_t* root) {
    const uint64_t unknown = 0x100100000;
    btrfs_set_inode_info change = { 0 };
    btrfs_inode_info info;
    wchar_t file[32];
    HANDLE h;

    swprintf(file, 32, L"%lsflags", root);
    put_text(file, "flags");

    h = open_path(file, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);

    read_inode_info(h, &info);

    change.flags = info.flags | unknown | INODE_NODUMP;
    change.flags_changed = TRUE;

    write_inode_info(h, &change);
    read_inode_info(h, &info);
    expect(!(info.flags & unknown) && info.flags & INODE_NODUMP, "the inode's flags", (NTSTATUS)(info.flags >> 8));
    CloseHandle(h);
}

// Turns the data of a file with two names into a stream, with one of the names open.
static NTSTATUS check_two_names(const wchar_t* root) {
    wchar_t file[32], other[32];
    const char* data = "";
    NTSTATUS status;
    HANDLE h;

    swprintf(file, 32, L"%lsname1", root);
    swprintf(other, 32, L"%lsname2", root);
    put_text(file, "data");

    if (!CreateHardLinkW(other, file, NULL))
        die("making a second name");

    h = open_path(other, GENERIC_READ, OPEN_EXISTING);
    status = rename_by_handle(file, L":stream:$DATA");

    if (status < 0)
        data = "data";

    expect(text_is(file, data) && text_is(other, data), "a file whose data should become a stream, by both names",
           status);

    CloseHandle(h);
    put_text(other, "new data");
    expect(text_is(file, "new data"), "what was written through one name, read through the other", 0);

    return status;
}

int run_oldhandles(int argc, wchar_t** argv) {
    wchar_t root[4] = { argv[0][0], L':', L'\\', 0 };
    NTSTATUS status;

    enable_manage_volume();
    check_read_only(root);
    check_flags(root);

    status = check_two_names(root);

    printf("OLDHANDLES faults=%d, data to a stream: %08lx\n", faults, (unsigned long)status);

    if (faults)
        return 1;

    printf("OLDHANDLES_OK\n");

    return 0;
}

// Changes that can't be saved any more have to be refused.
static void check_lost_changes(HANDLE file, HANDLE dir) {
    FILE_BASIC_INFO times = { .FileAttributes = FILE_ATTRIBUTE_HIDDEN };
    FILE_ZERO_DATA_INFORMATION zeros = { .BeyondFinalZero.QuadPart = 1 << 16 };
    FILE_DISPOSITION_INFO gone = { .DeleteFile = TRUE };
    LARGE_INTEGER size = { .QuadPart = 1000 };
    static uint8_t names[4096];
    NTSTATUS status;

    expect(!SetFilePointerEx(file, size, NULL, FILE_BEGIN) || !SetEndOfFile(file), "the size, by an old handle", 0);
    expect(!SetFileInformationByHandle(file, FileBasicInfo, &times, sizeof(times)), "the attributes, by an old handle", 0);
    expect(!SetFileInformationByHandle(file, FileDispositionInfo, &gone, sizeof(gone)), "a file deleted by an old handle", 0);
    expect(!GetFileInformationByHandleEx(dir, FileIdBothDirectoryInfo, names, sizeof(names)), "a list of files by an old handle", 0);

    status = set_ea(file, "ATTRIBUTE");
    expect(status < 0, "an extended attribute, by an old handle", status);
    status = ctl(file, FSCTL_SET_ZERO_DATA, &zeros, sizeof(zeros), NULL, 0);
    expect(status < 0, "zeros written by an old handle", status);
}

// Checks that handles from before the volume was dismounted are refused wherever a request takes a
// second handle.
int run_oldmount(int argc, wchar_t** argv) {
    enum { OLD, NEW };
    wchar_t root[8], aged[16], source[24], target[24];
    HANDLE roots[2], subvolumes[2], files[2], to[2];
    NTSTATUS status;

    swprintf(root, 8, L"%lc:\\", argv[0][0]);
    swprintf(aged, 16, L"%lsaged", root);
    swprintf(source, 24, L"%lsother.bin", root);
    enable_manage_volume();
    make_subvolume(root, L"aged");
    set_read_only(aged, true);

    for (int i = OLD; i <= NEW; i++) {
        LARGE_INTEGER size = { .QuadPart = 1 << 20 };

        if (i == NEW)
            dismount(argv[0]);

        swprintf(target, 24, L"%lstarget%d", root, i);

        roots[i] = open_path(root, FILE_LIST_DIRECTORY | FILE_ADD_SUBDIRECTORY | FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
        subvolumes[i] = open_path(aged, FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
        files[i] = open_path(source, GENERIC_READ | SYNCHRONIZE, OPEN_EXISTING);
        to[i] = open_path(target, GENERIC_READ | GENERIC_WRITE | DELETE | SYNCHRONIZE, CREATE_ALWAYS);

        if (!SetFilePointerEx(to[i], size, NULL, FILE_BEGIN) || !SetEndOfFile(to[i]))
            die("making the target of a clone");
    }

    for (int i = 0; i < 4; i++) {
        int a = i & 1, b = i >> 1;
        bool works = a == NEW && b == NEW;
        wchar_t name[8];
        char what[80];

        swprintf(name, 8, L"copy%d", i);
        status = snapshot_by_handle(roots[a], subvolumes[b], name);
        sprintf(what, "a snapshot, folder %s, subvolume %s", a ? "new" : "old", b ? "new" : "old");
        expect((status >= 0) == works, what, status);
        status = clone_range(files[b], 0, to[a], 0, 1 << 20);
        sprintf(what, "a clone, to %s, from %s", a ? "new" : "old", b ? "new" : "old");
        expect((status >= 0) == works, what, status);

        if (!works) {
            status = send_by_handle(subvolumes[a], subvolumes[b], subvolumes[b]);
            sprintf(what, "a send, subvolume %s, parent %s", a ? "new" : "old", b ? "new" : "old");
            expect(status < 0, what, status);
        }
    }

    check_lost_changes(to[OLD], roots[OLD]);

    for (int i = OLD; i <= NEW; i++) {
        CloseHandle(roots[i]);
        CloseHandle(subvolumes[i]);
        CloseHandle(files[i]);
        CloseHandle(to[i]);
    }

    commit(argv[0]);
    printf("OLDMOUNT %d faults\n", faults);

    if (!faults)
        printf("OLDMOUNT_OK\n");

    return faults ? 2 : 0;
}
