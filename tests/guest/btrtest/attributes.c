// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Extended attributes, ACLs and streams, both as created by btrfs receive and by Windows (test
// B26).

#include "btrtest.h"

// Whether the file or directory has this xattr with the given value.
static bool has_xattr(const wchar_t* path, const char* name, const char* value) {
    static char buf[1 << 16];
    btrfs_set_xattr* x = (btrfs_set_xattr*)buf;
    HANDLE h = open_path(path, GENERIC_READ, OPEN_EXISTING);

    memset(buf, 0, sizeof(buf));
    check(ctl(h, FSCTL_BTRFS_GET_XATTRS, NULL, 0, buf, sizeof(buf)), "FSCTL_BTRFS_GET_XATTRS");
    CloseHandle(h);

    for (; x->valuelen; x = (btrfs_set_xattr*)&x->data[x->namelen + x->valuelen]) {
        if (x->namelen == strlen(name) && !memcmp(x->data, name, x->namelen))
            return x->valuelen == strlen(value) && !memcmp(x->data + x->namelen, value, x->valuelen);
    }

    return false;
}

static HANDLE open_stream(const wchar_t* path) {
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, SHARE_ALL, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("opening a stream");

    return h;
}

// Names of the files for which we swap streams and data.
static wchar_t to_data[24], to_data_first[32], to_data_second[32];
static wchar_t to_stream[24], to_stream_first[32], to_stream_second[32];
static wchar_t gone[24], gone_first[32];

static void name_files(wchar_t letter) {
    swprintf(to_data, 24, L"%lc:\\to_data", letter);
    swprintf(to_data_first, 32, L"%ls:first", to_data);
    swprintf(to_data_second, 32, L"%ls:second", to_data);
    swprintf(to_stream, 24, L"%lc:\\to_stream", letter);
    swprintf(to_stream_first, 32, L"%ls:first", to_stream);
    swprintf(to_stream_second, 32, L"%ls:second", to_stream);
    swprintf(gone, 24, L"%lc:\\gone", letter);
    swprintf(gone_first, 32, L"%ls:first", gone);
}

// btrfs check reports longer names as damage, as Linux only supports up to 255 bytes.
static void check_length_of_names(HANDLE h) {
    char name[257] = "trusted.";
    NTSTATUS status;

    memset(name + 8, 'n', sizeof(name) - 9);

    status = set_xattr(h, name, "value", 5);
    expect(status < 0, "an xattr with a name of 256 bytes refused", status);

    status = set_xattr(h, "", "value", 5);
    expect(status < 0, "an xattr without a name refused", status);

    name[255] = 0;
    status = set_xattr(h, name, "value", 5);
    expect(status >= 0, "an xattr with a name of 255 bytes", status);
}

static void change_places(const wchar_t* letter) {
    NTSTATUS status;
    HANDLE h;

    put_text(to_data, "");
    put_text(to_data_first, "of the first stream");
    put_text(to_data_second, "of the second stream");
    SetFileAttributesW(to_data, FILE_ATTRIBUTE_HIDDEN | FILE_ATTRIBUTE_ARCHIVE);

    h = open_stream(to_data_second);
    status = set_xattr(h, "trusted.through a stream", "value", 5);

    expect(status >= 0, "an xattr set through a stream's handle", status);
    check_length_of_names(h);
    CloseHandle(h);
    put_text(to_stream, "of the file");
    put_text(to_stream_second, "of another stream");
    put_text(gone, "of a file to be deleted");
    commit(letter);

    status = rename_over(to_data_first, L"::$DATA", true);

    expect(status >= 0, "a stream made the file's data", status);

    status = rename_by_handle(to_stream, L":first:$DATA");

    expect(status >= 0, "the file's data made a stream", status);

    status = rename_by_handle(gone, L":first:$DATA");

    expect(status >= 0, "the data of a file to be deleted made a stream", status);
    put_text(gone_first, "written by its new name");
    expect(DeleteFileW(gone), "a file deleted whose data had become a stream", (NTSTATUS)GetLastError());
    commit(letter);
}

static void check_places(void) {
    DWORD attributes = GetFileAttributesW(to_data);

    expect(text_is(to_data, "of the first stream"), "the data that were a stream", 0);
    expect(GetFileAttributesW(to_data_first) == INVALID_FILE_ATTRIBUTES, "the stream that is the data now", 0);
    expect(text_is(to_data_second, "of the second stream"), "the other stream of the same file", 0);
    expect(has_xattr(to_data, "trusted.through a stream", "value"), "the xattr that was set through a stream's handle",
           0);

    expect(has_xattr(to_data_second, "trusted.through a stream", "value"), "the xattr, asked for through a stream", 0);
    expect(attributes == (FILE_ATTRIBUTE_HIDDEN | FILE_ATTRIBUTE_ARCHIVE), "the file's attributes",
           (NTSTATUS)attributes);

    expect(text_is(to_stream, ""), "the file whose data became a stream", 0);
    expect(text_is(to_stream_first, "of the file"), "the stream that was the data", 0);
    expect(text_is(to_stream_second, "of another stream"), "the other stream of that file", 0);
    expect(GetFileAttributesW(gone) == INVALID_FILE_ATTRIBUTES, "the deleted file", 0);
}

// If a file has several names, its streams belong to all of them. They have to remain if the name
// with which they were first opened gets deleted, even if somebody has them open with that name.
static void check_streams_of_links(wchar_t letter, bool open) {
    wchar_t first[24], second[24], stream_of_first[32], stream_of_second[32];
    HANDLE h = INVALID_HANDLE_VALUE;

    swprintf(first, 24, L"%lc:\\link_%d", letter, open);
    swprintf(second, 24, L"%lc:\\link_too_%d", letter, open);
    swprintf(stream_of_first, 32, L"%ls:s", first);
    swprintf(stream_of_second, 32, L"%ls:s", second);

    put_text(first, "data");
    put_text(stream_of_first, "of the first name");

    if (!CreateHardLinkW(second, first, NULL))
        die("linking a file");

    expect(text_is(stream_of_second, "of the first name"), "a stream by the file's other name", 0);

    if (open)
        h = open_stream(stream_of_first);

    if (!DeleteFileW(first))
        die("deleting one name of a file");

    expect(text_is(stream_of_second, "of the first name"), "a stream after one of the file's names was deleted", 0);
    put_text(stream_of_second, "of the second name");
    expect(text_is(stream_of_second, "of the second name"), "a stream written by the name that is left", 0);
    expect(text_is(second, "data"), "the data of a file, one of whose names was deleted", 0);

    if (open)
        CloseHandle(h);
}

// Turns a stream into the file's data, and the data into a stream. The rest of the file mustn't
// change, i.e. its name, other streams and attributes.
int run_streams(int argc, wchar_t** argv) {
    name_files(argv[0][0]);
    change_places(argv[0]);
    check_places();
    check_streams_of_links(argv[0][0], false);
    check_streams_of_links(argv[0][0], true);

    if (faults)
        return 1;

    printf("STREAMS_OK\n");

    return 0;
}

// Checks the same after the volume has been mounted again.
int run_streamsagain(int argc, wchar_t** argv) {
    name_files(argv[0][0]);
    check_places();

    if (faults)
        return 1;

    printf("STREAMSAGAIN_OK\n");

    return 0;
}

static NTSTATUS set_acl_xattr(HANDLE h, const void* sd, USHORT len) {
    return set_xattr(h, "security.NTACL", sd, len);
}

int run_aclagain(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    const wchar_t* sddl = argv[1];
    PSECURITY_DESCRIPTOR sd;
    ULONG len;
    HANDLE h;

    enable_manage_volume();

    if (!ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl, SDDL_REVISION_1, &sd, &len))
        die("reading the SDDL");

    h = open_path(path, FILE_WRITE_ATTRIBUTES | WRITE_DAC | WRITE_OWNER | SYNCHRONIZE, OPEN_EXISTING);

    check(set_acl_xattr(h, sd, (USHORT)len), "setting the ACL");
    commit(path);
    check(set_acl_xattr(h, NULL, 0), "removing the ACL");
    check(set_acl_xattr(h, sd, (USHORT)len), "setting the ACL again");
    CloseHandle(h);
    commit(path);
    printf("ACLAGAIN_OK\n");

    return 0;
}
