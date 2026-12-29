// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests deleting a subvolume while its files are open or mapped (test B19).

#include "btrtest.h"

#define FILE_SIZE (8u << 20)
#define DIR_ACCESS                                                                                               \
    (FILE_LIST_DIRECTORY | FILE_TRAVERSE | FILE_ADD_FILE | FILE_ADD_SUBDIRECTORY | FILE_READ_ATTRIBUTES |        \
     FILE_WRITE_ATTRIBUTES | SYNCHRONIZE)

// Handles for a subvolume and a file in it, and a view of another file, which we keep after they've
// been deleted.
typedef struct {
    HANDLE dir, file;
    uint8_t* view;
} old_handles;

// Creates a file whose data has already been allocated on disk, but which hasn't been committed
// yet.
static void make_file(const wchar_t* path, unsigned seed) {
    uint8_t* buf = VirtualAlloc(NULL, FILE_SIZE, MEM_COMMIT, PAGE_READWRITE);
    HANDLE h = CreateFileW(path, GENERIC_WRITE, 0, NULL, CREATE_ALWAYS, FILE_FLAG_NO_BUFFERING, NULL);
    DWORD n;

    fill_blocks(buf, FILE_SIZE, seed, true);

    if (h == INVALID_HANDLE_VALUE || !WriteFile(h, buf, FILE_SIZE, &n, NULL) || n != FILE_SIZE)
        die("making a file");

    CloseHandle(h);
    VirtualFree(buf, 0, MEM_RELEASE);
}

static NTSTATUS send_by_handle(HANDLE subvol, HANDLE parent, HANDLE clone) {
    btrfs_send_subvol b = { 0 };

    b.parent = parent;
    b.num_clones = clone != NULL;
    b.clones[0] = clone;

    return ctl(subvol, FSCTL_BTRFS_SEND_SUBVOL, &b, sizeof(b), NULL, 0);
}

static NTSTATUS received_by_handle(HANDLE subvol) {
    btrfs_received_subvol b = { .generation = 7 };

    memset(b.uuid, 0x5A, sizeof(b.uuid));

    return ctl(subvol, FSCTL_BTRFS_RECEIVED_SUBVOL, &b, sizeof(b), NULL, 0);
}

static void expect_refused(NTSTATUS status, const char* what, const char* when) {
    if (status != STATUS_FILE_DELETED && status != STATUS_ACCESS_DENIED) {
        fprintf(stderr, "FAIL %s, %s: %08lx\n", what, when, (unsigned long)status);
        exit(2);
    }
}

// It's up to the driver whether these work, but the volume mustn't get damaged. If the view can't
// be read any more this raises an exception, but not with WriteProcessMemory. Flushing the file
// does a commit.
static void use_old_handles(const old_handles* old, bool flush) {
    static uint8_t data[3 * SECTOR + 5];
    LARGE_INTEGER at = { .QuadPart = 2 * 1000 * 1000 + 1 };
    FILETIME t = { 0, 0x01D00000 };
    SIZE_T done;
    DWORD n;

    memset(data, 'x', sizeof(data));
    SetFilePointerEx(old->file, at, NULL, FILE_BEGIN);
    WriteFile(old->file, data, sizeof(data), &n, NULL);
    SetFilePointer(old->file, 0, NULL, FILE_END);
    WriteFile(old->file, data, sizeof(data), &n, NULL);

    if (flush)
        FlushFileBuffers(old->file);

    SetFilePointer(old->file, 0, NULL, FILE_BEGIN);
    ReadFile(old->file, data, SECTOR, &n, NULL);
    SetFileTime(old->file, &t, &t, &t);
    SetFileTime(old->dir, &t, &t, &t);

    for (uint32_t off = 0; off < FILE_SIZE; off += FILE_SIZE / 16)
        WriteProcessMemory(GetCurrentProcess(), old->view + off, data, SECTOR, &done);

    FlushViewOfFile(old->view, 0);
}

static void still_writable(const wchar_t* letter) {
    wchar_t path[40];
    char out[] = "the volume still works", in[sizeof(out)];
    HANDLE h;
    DWORD n;

    swprintf(path, 40, L"%lc:\\still writable.txt", letter[0]);

    h = open_path(path, GENERIC_READ | GENERIC_WRITE, CREATE_ALWAYS);

    if (!WriteFile(h, out, sizeof(out), &n, NULL) || !FlushFileBuffers(h))
        die("writing a file afterwards");

    SetFilePointer(h, 0, NULL, FILE_BEGIN);

    if (!ReadFile(h, in, sizeof(in), &n, NULL) || n != sizeof(in) || memcmp(in, out, sizeof(in)))
        die("reading a file afterwards");

    CloseHandle(h);

    if (!DeleteFileW(path))
        die("deleting a file afterwards");
}

static uint8_t* map_file(const wchar_t* path) {
    HANDLE h = open_path(path, GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING);
    HANDLE mapping = CreateFileMappingW(h, NULL, PAGE_READWRITE, 0, 0, NULL);
    uint8_t* view = mapping ? MapViewOfFile(mapping, FILE_MAP_WRITE, 0, 0, 0) : NULL;

    if (!view)
        die("mapping a file");

    CloseHandle(mapping);
    CloseHandle(h); // the view is enough to keep the file open

    return view;
}

// Tries to send and snapshot a deleted subvolume. root and keep are handles for the volume and a
// read-only subvolume.
static void check_requests(HANDLE root, HANDLE keep, HANDLE gone, bool committed) {
    const char* when = committed ? "after the commit" : "before the commit";
    FILE_BASIC_INFO read_only = { .FileAttributes = FILE_ATTRIBUTE_READONLY };
    NTSTATUS received;

    if (!committed)
        // only read-only subvolumes can be sent
        SetFileInformationByHandle(gone, FileBasicInfo, &read_only, sizeof(read_only));

    expect_refused(send_by_handle(gone, NULL, NULL), "sending a deleted subvolume", when);
    expect_refused(send_by_handle(keep, gone, NULL), "sending with a deleted parent", when);
    expect_refused(send_by_handle(keep, NULL, gone), "sending with a deleted clone source", when);

    received = received_by_handle(gone);

    if (committed) // before the commit the subvolume still exists, so this might work
        expect_refused(received, "marking a deleted subvolume as received", when);

    expect_refused(snapshot_by_handle(root, gone, L"copy"), "a snapshot of a deleted subvolume", when);
    expect_refused(snapshot_by_handle(gone, keep, L"copy"), "a snapshot into a deleted subvolume", when);
}

static void check_deleted_folder(const wchar_t* letter, HANDLE keep, bool committed) {
    wchar_t path[24];
    HANDLE folder;

    swprintf(path, 24, L"%lc:\\folder", letter[0]);

    if (!CreateDirectoryW(path, NULL))
        die("making a folder");

    if (committed)
        commit(letter);

    folder = open_path(path, DIR_ACCESS, OPEN_EXISTING);

    posix_delete(path);
    expect_refused(snapshot_by_handle(folder, keep, L"copy"), "a snapshot into a deleted folder", "before the commit");
    commit(letter);
    expect_refused(snapshot_by_handle(folder, keep, L"copy"), "a snapshot into a deleted folder", "after the commit");
    CloseHandle(folder);
}

// Creates a subvolume with an open file and a mapped one, deletes everything, and then carries on
// using it.
static void run_round(const wchar_t* letter, bool committed, bool requests, unsigned seed) {
    wchar_t subvolume[24], open[40], mapped[40], keep_path[24];
    wchar_t root_path[4] = { letter[0], L':', L'\\', 0 };
    HANDLE root, keep;
    old_handles old;

    swprintf(subvolume, 24, L"%lc:\\gone", letter[0]);
    swprintf(open, 40, L"%ls\\open.bin", subvolume);
    swprintf(mapped, 40, L"%ls\\mapped.bin", subvolume);
    swprintf(keep_path, 24, L"%lc:\\keep", letter[0]);
    commit(letter); // the rest is all in one transaction, unless the driver does a commit of its own in between
    make_subvolume(root_path, L"gone");
    make_file(open, seed);
    make_file(mapped, seed + 1);

    if (committed)
        commit(letter);

    root = open_path(root_path, DIR_ACCESS, OPEN_EXISTING);
    keep = open_path(keep_path, FILE_TRAVERSE | FILE_READ_ATTRIBUTES | SYNCHRONIZE, OPEN_EXISTING);
    old.dir = open_path(subvolume, DIR_ACCESS, OPEN_EXISTING);
    old.file = open_path(open, GENERIC_READ | GENERIC_WRITE, OPEN_EXISTING);
    old.view = map_file(mapped);

    posix_delete(open);
    posix_delete(mapped);
    use_old_handles(&old, false); // the file is deleted, but its subvolume still exists
    posix_delete(subvolume);
    use_old_handles(&old, false); // now the subvolume is gone as well

    if (requests)
        check_requests(root, keep, old.dir, false);

    commit(letter);
    use_old_handles(&old, true);

    if (requests)
        check_requests(root, keep, old.dir, true);

    commit(letter);
    still_writable(letter);

    CloseHandle(old.file);
    UnmapViewOfFile(old.view);
    commit(letter);
    CloseHandle(old.dir);
    commit(letter);
    still_writable(letter);

    if (requests)
        check_deleted_folder(letter, keep, committed);

    CloseHandle(keep);
    CloseHandle(root);
    commit(letter);
    still_writable(letter);
}

static uint64_t free_space(const wchar_t* letter) {
    wchar_t root[8];
    ULARGE_INTEGER n;

    swprintf(root, 8, L"%lc:\\", letter[0]);

    if (!GetDiskFreeSpaceExW(root, NULL, NULL, &n))
        die("GetDiskFreeSpaceEx");

    return n.QuadPart;
}

int run_delsubvol(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    int rounds = _wtoi(argv[1]);
    uint64_t before = 0, after = 0;

    enable_manage_volume();

    for (int i = -4; i < rounds * 4; i++) { // the first four rounds are for anything that's only allocated once
        if (!i)
            before = free_space(letter);

        run_round(letter, i & 1, i & 2, (unsigned)(i + 5) * 2);
    }

    // files that were mapped get closed a bit later
    for (int i = 0; i < 90; i++) {
        commit(letter);

        after = free_space(letter);

        if (after + (4 << 20) >= before)
            break;

        Sleep(1000);
    }

    printf("DELSUBVOL rounds=%d free=%llu to %llu\n", rounds * 4, (unsigned long long)before,
           (unsigned long long)after);

    if (after + (4 << 20) < before) {
        printf("FAIL space was lost\n");

        return 1;
    }

    printf("DELSUBVOL_OK\n");

    return 0;
}
