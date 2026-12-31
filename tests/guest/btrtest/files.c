// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Commands for getting and changing WinBtrfs' information about files.

#include "btrtest.h"

void read_inode_info(HANDLE h, btrfs_inode_info* info) {
    check(ctl(h, FSCTL_BTRFS_GET_INODE_INFO, NULL, 0, info, sizeof(*info)), "FSCTL_BTRFS_GET_INODE_INFO");
}

void write_inode_info(HANDLE h, btrfs_set_inode_info* info) {
    check(ctl(h, FSCTL_BTRFS_SET_INODE_INFO, info, sizeof(*info), NULL, 0), "FSCTL_BTRFS_SET_INODE_INFO");
}

// A partial cluster at the end of the file counts as a whole one.
NTSTATUS clone_range(HANDLE from, uint64_t from_offset, HANDLE to, uint64_t to_offset, uint64_t length) {
    struct { HANDLE file; LARGE_INTEGER from, to, count; } request; // DUPLICATE_EXTENTS_DATA

    request.file = from;
    request.from.QuadPart = (LONGLONG)from_offset;
    request.to.QuadPart = (LONGLONG)to_offset;
    request.count.QuadPart = (LONGLONG)length;

    return ctl(to, FSCTL_DUPLICATE_EXTENTS_TO_FILE, &request, sizeof(request), NULL, 0);
}

// Deletes a file in the same way as DeleteFile. The name disappears immediately, even if others
// have the file open.
void posix_delete(const wchar_t* path) {
    DWORD flags = 0x13; // FILE_DISPOSITION_DELETE, _POSIX_SEMANTICS and _IGNORE_READONLY_ATTRIBUTE
    HANDLE h = open_path(path, DELETE | SYNCHRONIZE, OPEN_EXISTING);

    if (!SetFileInformationByHandle(h, 21, &flags, sizeof(flags))) // FileDispositionInfoEx
        die("deleting");

    CloseHandle(h);

    if (GetFileAttributesW(path) != INVALID_FILE_ATTRIBUTES) {
        fprintf(stderr, "FAIL %ls is still there after it was deleted\n", path);
        exit(2);
    }
}

void put_text(const wchar_t* path, const char* text) {
    HANDLE h = open_path(path, GENERIC_WRITE, OPEN_ALWAYS);
    DWORD n;

    if (!WriteFile(h, text, (DWORD)strlen(text), &n, NULL) || !SetEndOfFile(h))
        die("writing a small file");

    CloseHandle(h);
}

bool text_is(const wchar_t* path, const char* text) {
    HANDLE h = open_path(path, GENERIC_READ, OPEN_EXISTING);
    char buf[64] = { 0 };
    DWORD n;
    bool same = ReadFile(h, buf, sizeof(buf) - 1, &n, NULL) && !strcmp(buf, text);

    CloseHandle(h);

    return same;
}

NTSTATUS rename_over(const wchar_t* path, const wchar_t* to, bool replace) {
    struct { FILE_RENAME_INFORMATION i; wchar_t more[64]; } r = { 0 };
    HANDLE h = CreateFileW(path, DELETE | SYNCHRONIZE, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL,
                           OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS, NULL);

    IO_STATUS_BLOCK iosb;
    NTSTATUS status;

    if (h == INVALID_HANDLE_VALUE)
        return STATUS_ACCESS_DENIED;

    r.i.ReplaceIfExists = replace;
    r.i.FileNameLength = (ULONG)(wcslen(to) * sizeof(WCHAR));

    memcpy(r.i.FileName, to, r.i.FileNameLength);

    status = NtSetInformationFile(h, &iosb, &r, sizeof(r), (FILE_INFORMATION_CLASS)10); // FileRenameInformation

    CloseHandle(h);

    return status;
}

NTSTATUS rename_by_handle(const wchar_t* path, const wchar_t* to) {
    return rename_over(path, to, false);
}

NTSTATUS set_xattr(HANDLE h, const char* name, const void* value, USHORT len) {
    const USHORT n = (USHORT)strlen(name);
    btrfs_set_xattr* x = calloc(1, sizeof(*x) + n + len);
    NTSTATUS status;

    x->namelen = n;
    x->valuelen = len;

    memcpy(x->data, name, n);

    if (len)
        memcpy(x->data + n, value, len);

    status = ctl(h, FSCTL_BTRFS_SET_XATTR, x, (ULONG)(offsetof(btrfs_set_xattr, data) + n + len), NULL, 0);

    free(x);

    return status;
}

int run_compress(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    HANDLE h = open_path(path, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_set_inode_info s = { 0 };
    btrfs_inode_info i;

    read_inode_info(h, &i);

    s.flags = i.flags | INODE_COMPRESS;
    s.flags_changed = TRUE;
    s.compression_type = BTRFS_COMPRESS_ZSTD;
    s.compression_type_changed = TRUE;

    write_inode_info(h, &s);
    printf("COMPRESS_OK\n");

    return 0;
}

int run_nocow(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    HANDLE h = open_path(path, FILE_READ_ATTRIBUTES | FILE_WRITE_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_set_inode_info s = { 0 };
    btrfs_inode_info i;

    read_inode_info(h, &i);

    s.flags = i.flags | INODE_NODATACOW;
    s.flags_changed = TRUE;

    write_inode_info(h, &s);
    printf("NOCOW_OK\n");

    return 0;
}

int run_info(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    HANDLE h = open_path(path, FILE_READ_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_inode_info i;

    read_inode_info(h, &i);
    printf("INFO subvol=%llu inode=%llu size=%llu/%llu/%llu/%llu\nINFO_OK\n", (unsigned long long)i.subvol,
           (unsigned long long)i.inode, (unsigned long long)i.disk_size_uncompressed,
           (unsigned long long)i.disk_size_zlib, (unsigned long long)i.disk_size_lzo,
           (unsigned long long)i.disk_size_zstd);

    return 0;
}

int run_inode(int argc, wchar_t** argv) {
    HANDLE h = open_path(argv[0], FILE_WRITE_ATTRIBUTES | WRITE_DAC | WRITE_OWNER | SYNCHRONIZE, OPEN_EXISTING);
    btrfs_set_inode_info s = { 0 };

    s.mode = wcstoul(argv[1], NULL, 8);
    s.uid = wcstoul(argv[2], NULL, 10);
    s.gid = wcstoul(argv[3], NULL, 10);
    s.mode_changed = s.uid_changed = s.gid_changed = TRUE;

    write_inode_info(h, &s);
    printf("INODE_OK\n");

    return 0;
}

int run_stream(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    const wchar_t* name = argv[1];
    const wchar_t* value = argc >= 3 ? argv[2] : NULL;
    wchar_t full[400];
    DWORD n;

    swprintf(full, 400, L"%ls:%ls", path, name);

    if (value) {
        HANDLE h = open_path(full, GENERIC_WRITE, OPEN_ALWAYS);

        if (!SetEndOfFile(h) || !WriteFile(h, value, (DWORD)(wcslen(value) * sizeof(WCHAR)), &n, NULL) ||
            !CloseHandle(h))
            die("writing the stream");
    } else if (!DeleteFileW(full))
        die("deleting the stream");

    printf("STREAM_OK\n");

    return 0;
}

int run_reflink(int argc, wchar_t** argv) {
    HANDLE from = open_path(argv[0], GENERIC_READ, OPEN_EXISTING);
    HANDLE to = open_path(argv[1], GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);
    FILE_END_OF_FILE_INFO eof;

    if (!GetFileSizeEx(from, &eof.EndOfFile))
        die("GetFileSizeEx");

    if (!SetFileInformationByHandle(to, FileEndOfFileInfo, &eof, sizeof(eof)))
        die("FileEndOfFileInfo");

    if (eof.EndOfFile.QuadPart)
        check(clone_range(from, 0, to, 0, (eof.EndOfFile.QuadPart + SECTOR - 1) & ~(LONGLONG)(SECTOR - 1)),
              "FSCTL_DUPLICATE_EXTENTS_TO_FILE");

    printf("REFLINK_OK\n");

    return 0;
}

// Clones whole clusters to a file that ends within the last of them, and extends the file. What's behind
// its old end has to be zeroes, not the other file's data.
static DWORD clone_tail(HANDLE from, const wchar_t* path, uint64_t offset, uint64_t size) {
    static uint8_t want[8 * SECTOR], got[8 * SECTOR];
    HANDLE to = open_path(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);
    uint64_t whole = (size + SECTOR - 1) & ~(uint64_t)(SECTOR - 1);
    FILE_END_OF_FILE_INFO eof;
    OVERLAPPED start = { 0 };
    DWORD n, i, wrong = 0;

    eof.EndOfFile.QuadPart = (LONGLONG)size;

    if (!SetFileInformationByHandle(to, FileEndOfFileInfo, &eof, sizeof(eof)))
        die("FileEndOfFileInfo");

    check(clone_range(from, offset, to, offset, whole - offset), "FSCTL_DUPLICATE_EXTENTS_TO_FILE");

    eof.EndOfFile.QuadPart = sizeof(got);

    if (!SetFileInformationByHandle(to, FileEndOfFileInfo, &eof, sizeof(eof)))
        die("extending the clone");

    memset(want, 0, sizeof(want));
    start.Offset = (DWORD)offset;

    if (!ReadFile(from, want + offset, (DWORD)(size - offset), &n, &start) || n != size - offset)
        die("reading the original");

    start.Offset = 0;

    if (!ReadFile(to, got, sizeof(got), &n, &start) || n != sizeof(got))
        die("reading the clone");

    for (i = 0; i < sizeof(got); i++)
        wrong += got[i] != want[i];

    CloseHandle(to);

    return wrong;
}

int run_clonetail(int argc, wchar_t** argv) {
    HANDLE from = open_path(argv[0], GENERIC_READ, OPEN_EXISTING);
    DWORD whole = clone_tail(from, argv[1], 0, 4 * SECTOR + 100); // several clusters
    DWORD last = clone_tail(from, argv[1], 4 * SECTOR, 4 * SECTOR + 100); // only the one with the end

    printf("CLONETAIL whole=%lu last=%lu\nCLONETAIL_OK\n", whole, last);

    return 0;
}

int run_symwrite(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    static const wchar_t target[] = L"reparse1";
    const USHORT tlen = (USHORT)(wcslen(target) * sizeof(wchar_t));
    uint8_t rbuf[512] = { 0 }, data[4096];
    struct {
        ULONG tag;
        USHORT datalen, reserved;
        USHORT subst_off, subst_len, print_off, print_len;
        ULONG flags;
        wchar_t names[1];
    }* r = (void*)rbuf;

    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_NEW, 0, NULL);
    DWORD ret;
    LARGE_INTEGER size;

    if (h == INVALID_HANDLE_VALUE)
        die("creating the file");

    r->tag = IO_REPARSE_TAG_SYMLINK;
    r->subst_off = 0;
    r->subst_len = tlen;
    r->print_off = tlen;
    r->print_len = tlen;
    r->flags = 1; // SYMLINK_FLAG_RELATIVE

    memcpy(r->names, target, tlen);
    memcpy((uint8_t*)r->names + tlen, target, tlen);

    r->datalen = (USHORT)(offsetof(__typeof__(*r), names) - 8 + 2 * tlen);

    if (!DeviceIoControl(h, FSCTL_SET_REPARSE_POINT, r, r->datalen + 8, NULL, 0, &ret, NULL))
        die("FSCTL_SET_REPARSE_POINT");

    for (int i = 0; i < 4096; i++)
        data[i] = (uint8_t)(rand() >> 3);

    if (!WriteFile(h, data, sizeof(data), &ret, NULL) || ret != sizeof(data))
        die("WriteFile");

    GetFileSizeEx(h, &size);
    CloseHandle(h);
    printf("SYMWRITE size=%lld\nSYMWRITE_OK\n", (long long)size.QuadPart);

    return 0;
}

int run_reread(int argc, wchar_t** argv) {
    const wchar_t* path = argv[0];
    int times = _wtoi(argv[1]);
    HANDLE h = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL,
                           OPEN_EXISTING, FILE_FLAG_NO_BUFFERING, NULL);

    uint8_t* buf = VirtualAlloc(NULL, 1 << 20, MEM_COMMIT, PAGE_READWRITE);
    LONG before = 0, after;
    int extents = 0;

    if (h == INVALID_HANDLE_VALUE || !buf)
        die("opening the file");

    // an extra time before we start counting, for anything that's only allocated once
    for (int i = -1; i < times; i++) {
        LARGE_INTEGER start = { .QuadPart = 0 };
        DWORD n;

        if (!i)
            before = nonpaged_pieces();

        if (!SetFilePointerEx(h, start, NULL, FILE_BEGIN))
            die("going back");

        do {
            if (!ReadFile(h, buf, 1 << 20, &n, NULL))
                die("reading");

            extents += n >> 17;
        } while (n == 1 << 20);
    }

    after = nonpaged_pieces();

    printf("REREAD allocations=%ld to %ld, about %d extents read\n", before, after, extents);

    if (after - before > extents / 4) {
        printf("FAIL the driver's nonpaged memory grows\n");

        return 1;
    }

    printf("REREAD_OK\n");

    return 0;
}

static HANDLE open_by_id(HANDLE dir, LARGE_INTEGER file) {
    FILE_ID_DESCRIPTOR id = { .dwSize = sizeof(id), .Type = FileIdType, .FileId = file };

    return OpenFileById(dir, &id, FILE_READ_ATTRIBUTES, SHARE_ALL, NULL, FILE_FLAG_BACKUP_SEMANTICS |
                        FILE_FLAG_OPEN_REPARSE_POINT);
}

static void expect_type(HANDLE h, int type, const wchar_t* name, const char* by) {
    btrfs_inode_info info = { 0 };

    read_inode_info(h, &info);

    if (info.type != type) {
        printf("%ls by %s is of type %d\n", name, by, info.type);

        faults++;
    }
}

static void check_by_id(const wchar_t* path, HANDLE dir, const FILE_ID_BOTH_DIR_INFO* entry, const wchar_t* name,
                        int type) {
    wchar_t from[MAX_PATH], to[MAX_PATH], inside[MAX_PATH];
    HANDLE by_id, by_name;

    swprintf(from, MAX_PATH, L"%ls\\%ls", path, name);
    swprintf(to, MAX_PATH, L"%ls\\%ls.renamed", path, name);
    swprintf(inside, MAX_PATH, L"%ls\\inside", from);

    by_id = open_by_id(dir, entry->FileId);

    if (by_id == INVALID_HANDLE_VALUE) {
        printf("%ls by ID: error %lu\n", name, GetLastError());

        faults++;

        return;
    }

    by_name = open_path(from, FILE_READ_ATTRIBUTES, OPEN_EXISTING);

    expect_type(by_id, type, name, "ID");
    expect_type(by_name, type, name, "name");
    expect(GetFileAttributesW(inside) == INVALID_FILE_ATTRIBUTES, "nothing is in it", 0);
    expect(MoveFileW(from, to), "renaming it", (NTSTATUS)GetLastError());
    CloseHandle(by_id);
    CloseHandle(by_name);
}

// Opens files of each type by ID before anybody has opened them by name. The driver has to find out
// the type itself, and also uses this later when they're opened by name or renamed.
int run_byid(int argc, wchar_t** argv) {
    static const wchar_t* const names[] = { L"file", L"dir", L"chr", L"blk", L"fifo", L"sock", L"sym" }; // types 1 to 7
    static uint64_t buf[1 << 13];
    HANDLE dir = open_path(argv[0], GENERIC_READ, OPEN_EXISTING);
    FILE_ID_BOTH_DIR_INFO* entry = (FILE_ID_BOTH_DIR_INFO*)buf;
    int seen = 0;

    if (!GetFileInformationByHandleEx(dir, FileIdBothDirectoryInfo, buf, sizeof(buf)))
        die("listing");

    for (;;) {
        for (int i = 0; i < (int)ARRAYSIZE(names); i++) {
            size_t length = wcslen(names[i]) * sizeof(WCHAR);

            if (entry->FileNameLength != length || memcmp(entry->FileName, names[i], length))
                continue;

            seen++;

            check_by_id(argv[0], dir, entry, names[i], i + 1);
        }

        if (!entry->NextEntryOffset)
            break;

        entry = (FILE_ID_BOTH_DIR_INFO*)((uint8_t*)entry + entry->NextEntryOffset);
    }

    expect(seen == ARRAYSIZE(names), "all kinds of files are there", seen);

    if (faults)
        return 1;

    printf("BYID_OK\n");

    return 0;
}
