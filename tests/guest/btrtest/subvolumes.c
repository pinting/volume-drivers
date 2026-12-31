// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

#include "btrtest.h"

void make_subvolume(const wchar_t* dir, const wchar_t* name) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_create_subvol, name) + n;
    btrfs_create_subvol* b = calloc(1, len + sizeof(WCHAR));
    HANDLE h = open_path(dir, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    b->namelen = (USHORT)n;

    memcpy(b->name, name, n);
    check(ctl(h, FSCTL_BTRFS_CREATE_SUBVOL, b, (ULONG)len, NULL, 0), "FSCTL_BTRFS_CREATE_SUBVOL");
    CloseHandle(h);
    free(b);
}

NTSTATUS snapshot_by_handle(HANDLE dir, HANDLE subvol, const wchar_t* name) {
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_create_snapshot, name) + n;
    btrfs_create_snapshot* b = calloc(1, len + sizeof(WCHAR));
    NTSTATUS status;

    b->subvol = subvol;
    b->namelen = (uint16_t)n;

    memcpy(b->name, name, n);

    status = ctl(dir, FSCTL_BTRFS_CREATE_SNAPSHOT, b, (ULONG)len, NULL, 0);

    free(b);

    return status;
}

int run_subvol(int argc, wchar_t** argv) {
    const wchar_t* dir = argv[0];
    const wchar_t* name = argv[1];

    make_subvolume(dir, name);
    printf("SUBVOL_OK\n");

    return 0;
}

int run_snapshot(int argc, wchar_t** argv) {
    const wchar_t* name = argv[2];
    size_t n = wcslen(name) * sizeof(WCHAR), len = offsetof(btrfs_create_snapshot, name) + n;
    btrfs_create_snapshot* b = calloc(1, len + sizeof(WCHAR));
    HANDLE dir = open_path(argv[1], FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    b->subvol = open_path(argv[0], FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
    b->readonly = argc >= 4;
    b->namelen = (uint16_t)n;

    memcpy(b->name, name, n);
    check(ctl(dir, FSCTL_BTRFS_CREATE_SNAPSHOT, b, (ULONG)len, NULL, 0), "FSCTL_BTRFS_CREATE_SNAPSHOT");
    printf("SNAPSHOT_OK\n");

    return 0;
}

// If this took any longer, Windows would write the data itself before the snapshot.
int run_newsnap(int argc, wchar_t** argv) {
    HANDLE from = open_path(argv[1], GENERIC_READ | SYNCHRONIZE, OPEN_EXISTING), root, h;
    DWORD size = GetFileSize(from, NULL), n = 0;
    void* data = malloc(size);
    wchar_t path[MAX_PATH];

    if (!ReadFile(from, data, size, &n, NULL) || n != size)
        check(STATUS_UNSUCCESSFUL, "reading the source");

    swprintf(path, MAX_PATH, L"%ls\\new.bin", argv[0]);
    root = open_path(argv[0], FILE_ADD_SUBDIRECTORY | FILE_TRAVERSE | SYNCHRONIZE, OPEN_EXISTING);
    h = open_path(path, GENERIC_WRITE | SYNCHRONIZE, CREATE_ALWAYS);

    if (!WriteFile(h, data, size, &n, NULL) || n != size)
        check(STATUS_UNSUCCESSFUL, "writing the file");

    CloseHandle(h);
    check(snapshot_by_handle(root, root, argv[2]), "FSCTL_BTRFS_CREATE_SNAPSHOT");
    printf("NEWSNAP_OK\n");

    return 0;
}

int run_snapvolume(int argc, wchar_t** argv) {
    const wchar_t* letter = argv[0];
    wchar_t path[8];
    HANDLE dir, volume;
    NTSTATUS status;

    swprintf(path, 8, L"%lc:\\", letter[0]);

    dir = open_path(path, FILE_ADD_SUBDIRECTORY | SYNCHRONIZE, OPEN_EXISTING);

    swprintf(path, 8, L"\\\\.\\%lc:", letter[0]);

    // If we only asked for access to attributes, the open wouldn't reach the filesystem, and the
    // handle wouldn't belong to it.
    volume = CreateFileW(path, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (volume == INVALID_HANDLE_VALUE)
        die("opening the volume");

    status = snapshot_by_handle(dir, volume, L"ofvolume");

    printf("SNAPVOLUME status=%08lx\n", (unsigned long)status);

    if (status >= 0)
        return 1;

    printf("SNAPVOLUME_OK\n");

    return 0;
}
