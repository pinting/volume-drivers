// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Lists the mounted ext4 volumes.

#include "e4diag.h"

static STORAGE_DEVICE_NUMBER query_number(const wchar_t* volume) {
    STORAGE_DEVICE_NUMBER number = { .DeviceNumber = (DWORD)-1, .PartitionNumber = (DWORD)-1 };
    wchar_t device[MAX_PATH];
    size_t length = wcslen(volume);
    DWORD done;
    HANDLE h;

    wcscpy(device, volume);

    // open the volume device rather than its root directory
    if (length && device[length - 1] == L'\\')
        device[length - 1] = 0;

    h = CreateFileW(device, 0, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);

    if (h == INVALID_HANDLE_VALUE)
        return number;

    DeviceIoControl(h, IOCTL_STORAGE_GET_DEVICE_NUMBER, NULL, 0, &number, sizeof(number), &done, NULL);
    CloseHandle(h);

    return number;
}

static void print_paths(const wchar_t* volume) {
    wchar_t paths[4096] = { 0 };
    DWORD length;

    GetVolumePathNamesForVolumeNameW(volume, paths, ARRAYSIZE(paths), &length);

    for (wchar_t* path = paths; *path; path += wcslen(path) + 1)
        printf("%ls%ls", path == paths ? L"" : L"|", path);
}

static void print_volume(const wchar_t* volume) {
    wchar_t file_system[64], label[MAX_PATH + 1];
    DWORD serial, longest, flags;
    STORAGE_DEVICE_NUMBER number;

    if (!GetVolumeInformationW(volume, label, ARRAYSIZE(label), &serial, &longest, &flags, file_system,
                               ARRAYSIZE(file_system)) ||
        wcscmp(file_system, L"ext4"))
        return;

    number = query_number(volume);

    printf("VOL %ls disk=%ld part=%ld paths=", volume, (long)number.DeviceNumber, (long)number.PartitionNumber);
    print_paths(volume);
    printf(" serial=%08lx label=%ls\n", serial, label);
}

int list_volumes(void) {
    wchar_t volume[MAX_PATH];
    HANDLE find = FindFirstVolumeW(volume, MAX_PATH);

    if (find == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "FindFirstVolume: error %lu\n", GetLastError());

        return OTHER_ERROR;
    }

    do
        print_volume(volume);
    while (FindNextVolumeW(find, volume, MAX_PATH));

    FindVolumeClose(find);

    return 0;
}
