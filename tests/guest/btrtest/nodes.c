// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Tests files created with FSCTL_BTRFS_MKNOD (test B26).

#include "btrtest.h"

#define THREADS 6

static wchar_t dir_path[32];
static int count;
static volatile LONG* made; // number of threads that have created each name
static volatile LONG flusher_stop;

static NTSTATUS make_node(HANDLE dir, const wchar_t* name, wchar_t type, uint32_t major, uint32_t minor) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_mknod, name) + n;
    btrfs_mknod* b = calloc(1, len + sizeof(WCHAR));
    NTSTATUS status;

    // BTRFS_FT_REG_FILE, ...
    b->type = type == L'f' ? 1 : type == L'd' ? 2 : type == L'c' ? 3 : type == L'b' ? 4 : type == L'p' ? 5 : 6;
    b->rdev = (minor & 0xFF) | (major & 0xFFF) << 8 | (uint64_t)(minor & ~0xFFu) << 12 |
        (uint64_t)(major & ~0xFFFu) << 32;

    b->namelen = (uint16_t)n;

    memcpy(b->name, name, n);

    status = ctl(dir, FSCTL_BTRFS_MKNOD, b, (ULONG)len, NULL, 0);

    free(b);

    return status;
}

int run_mknod(int argc, wchar_t** argv) {
    uint32_t major = argc >= 5 ? _wtoi(argv[3]) : 0, minor = argc >= 5 ? _wtoi(argv[4]) : 0;
    HANDLE dir = open_path(argv[0], FILE_ADD_FILE | FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    check(make_node(dir, argv[1], argv[2][0], major, minor), "FSCTL_BTRFS_MKNOD");
    printf("MKNOD_OK\n");

    return 0;
}

static void make_by_request(HANDLE dir, const wchar_t* name, int i) {
    NTSTATUS status = make_node(dir, name, i % 10 ? L'f' : L'd', 0, 0);

    if (status == STATUS_OBJECT_NAME_COLLISION)
        return;

    if (status < 0) {
        fprintf(stderr, "FAIL making %ls beside others: %08lx\n", name, (unsigned long)status);
        exit(2);
    }

    InterlockedIncrement(&made[i]);
}

static void make_as_usual(const wchar_t* name, int i) {
    wchar_t path[48];
    HANDLE h;

    swprintf(path, 48, L"%ls\\%ls", dir_path, name);

    h = CreateFileW(path, GENERIC_WRITE, SHARE_ALL, NULL, CREATE_NEW, 0, NULL);

    if (h != INVALID_HANDLE_VALUE) {
        InterlockedIncrement(&made[i]);
        CloseHandle(h);
    // access denied, because it's a directory
    } else if (GetLastError() != ERROR_FILE_EXISTS && GetLastError() != ERROR_ACCESS_DENIED)
        die("creating a file beside the requests");
}

// The threads go through the names in the same order, so usually several want the same one.
static DWORD WINAPI run_maker(void* p) {
    bool by_request = (uintptr_t)p % 3 != 0;
    HANDLE dir = open_path(dir_path, FILE_ADD_FILE | FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    for (int i = 0; i < count; i++) {
        wchar_t name[16];

        swprintf(name, 16, L"node%d", i);

        if (by_request)
            make_by_request(dir, name, i);
        else
            make_as_usual(name, i);
    }

    CloseHandle(dir);

    return 0;
}

static DWORD WINAPI run_flusher(void* letter) {
    while (!flusher_stop)
        commit(letter);

    return 0;
}

static void make_all(const wchar_t* letter) {
    HANDLE threads[THREADS];
    HANDLE flusher = CreateThread(NULL, 0, run_flusher, (void*)letter, 0, NULL);

    for (uintptr_t i = 0; i < THREADS; i++)
        threads[i] = CreateThread(NULL, 0, run_maker, (void*)i, 0, NULL);

    WaitForMultipleObjects(THREADS, threads, TRUE, INFINITE);

    flusher_stop = 1;

    WaitForSingleObject(flusher, INFINITE);
}

static int count_listed(void) {
    WIN32_FIND_DATAW found;
    wchar_t path[48];
    HANDLE find;
    int listed = 0;

    swprintf(path, 48, L"%ls\\node*", dir_path);

    find = FindFirstFileW(path, &found);

    if (find == INVALID_HANDLE_VALUE)
        die("listing the directory");

    do
        listed++;
    while (FindNextFileW(find, &found));

    FindClose(find);

    return listed;
}

static NTSTATUS make_in_deleted(const wchar_t* letter) {
    wchar_t path[48];
    HANDLE dir;
    NTSTATUS status;

    swprintf(path, 48, L"%lc:\\goes", letter[0]);

    if (!CreateDirectoryW(path, NULL))
        die("making the directory to delete");

    dir = open_path(path, FILE_ADD_FILE | SYNCHRONIZE, OPEN_EXISTING);

    posix_delete(path);

    status = make_node(dir, L"orphan", L'f', 0, 0);

    CloseHandle(dir);

    return status;
}

// Returns by how much the driver's nonpaged memory has grown after creating files and committing
// them.
static LONG kept_after(const wchar_t* letter, const wchar_t* prefix, bool by_request) {
    HANDLE dir = open_path(dir_path, FILE_ADD_FILE | SYNCHRONIZE, OPEN_EXISTING);
    LONG before, more = 0;

    commit(letter);

    before = nonpaged_pieces();

    for (int i = 0; i < count; i++) {
        wchar_t name[16], path[48];

        swprintf(name, 16, L"%ls%d", prefix, i);
        swprintf(path, 48, L"%ls\\%ls", dir_path, name);

        if (by_request)
            check(make_node(dir, name, L'f', 0, 0), "making a file");
        else
            CloseHandle(open_path(path, GENERIC_WRITE, CREATE_NEW));
    }

    for (int i = 0; i < 10; i++) { // wait until it has freed them
        commit(letter);

        more = nonpaged_pieces() - before;

        if (more < count / 4)
            break;

        Sleep(1000);
    }

    CloseHandle(dir);

    return more;
}

int run_mknods(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    int none = 0, twice = 0, listed;
    LONG usual, requested;
    NTSTATUS status;

    enable_manage_volume();

    count = _wtoi(argv[1]);
    made = calloc(count, sizeof(LONG));

    swprintf(dir_path, 32, L"%lc:\\mknods", letter[0]);

    if (!made || !CreateDirectoryW(dir_path, NULL))
        die("making the directory");

    make_all(letter);

    for (int i = 0; i < count; i++) {
        none += !made[i];
        twice += made[i] > 1;
    }

    listed = count_listed();
    status = make_in_deleted(letter);
    usual = kept_after(letter, L"usual", false);
    requested = kept_after(letter, L"asked", true);

    printf("MKNODS names=%d listed=%d nobody's=%d twice=%d deleted=%08lx kept=%ld of the usual, %ld of the requested\n",
           count, listed, none, twice, (unsigned long)status, usual, requested);

    if (none || twice || listed != count || status >= 0 || requested > usual + count / 4) {
        printf("FAIL files made by FSCTL_BTRFS_MKNOD\n");

        return 1;
    }

    printf("MKNODS_OK\n");

    return 0;
}
