// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Opens the device and does I/O on it.

#include "blktest.h"
#include <stddef.h>

disk device;

// Locks the volume and dismounts any filesystem, so that nobody else is using the device.
static void lock_volume(HANDLE h) {
    DWORD done;

    // when a volume gets a drive letter Windows has a look at it, and locking it fails during this
    // time
    for (int tries = 0; !DeviceIoControl(h, FSCTL_LOCK_VOLUME, NULL, 0, NULL, 0, &done, NULL); tries++) {
        if (tries == 100)
            die("FSCTL_LOCK_VOLUME");

        Sleep(100);
    }

    if (!DeviceIoControl(h, FSCTL_DISMOUNT_VOLUME, NULL, 0, NULL, 0, &done, NULL))
        die("FSCTL_DISMOUNT_VOLUME");
}

void open_device(const wchar_t* path) {
    GET_LENGTH_INFORMATION length;
    DISK_GEOMETRY geometry;
    DWORD done;
    HANDLE h = CreateFileW(path, GENERIC_READ | GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING,
                           FILE_FLAG_NO_BUFFERING | FILE_FLAG_OVERLAPPED, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("open device");

    // \\.\PhysicalDriveN is a whole disk, which doesn't have a volume to lock (used for benchmarks)
    if (!wcsstr(path, L"PhysicalDrive"))
        lock_volume(h);

    DeviceIoControl(h, FSCTL_ALLOW_EXTENDED_DASD_IO, NULL, 0, NULL, 0, &done, NULL);

    if (!DeviceIoControl(h, IOCTL_DISK_GET_DRIVE_GEOMETRY, NULL, 0, &geometry, sizeof(geometry), &done, NULL))
        die("IOCTL_DISK_GET_DRIVE_GEOMETRY");

    if (!DeviceIoControl(h, IOCTL_DISK_GET_LENGTH_INFO, NULL, 0, &length, sizeof(length), &done, NULL))
        die("IOCTL_DISK_GET_LENGTH_INFO");

    device.handle = h;
    device.size = (uint64_t)length.Length.QuadPart;
    device.sector_size = geometry.BytesPerSector;

    if (device.sector_size < UNIT || device.sector_size % UNIT || device.size % device.sector_size) {
        printf("FATAL odd geometry: %lu-byte sectors, %llu bytes\n", device.sector_size, device.size);
        ExitProcess(2);
    }

    device.sector_units = device.sector_size / UNIT;
    device.units = device.size / UNIT;
    device.sectors = device.size / device.sector_size;
}

bool try_io(bool write, uint64_t offset, void* data, DWORD size, HANDLE event, DWORD* error) {
    OVERLAPPED overlapped = { .Offset = (DWORD)offset, .OffsetHigh = (DWORD)(offset >> 32), .hEvent = event };
    DWORD done = 0;
    BOOL ok;

    if (write)
        ok = WriteFile(device.handle, data, size, NULL, &overlapped);
    else
        ok = ReadFile(device.handle, data, size, NULL, &overlapped);

    if (ok || GetLastError() == ERROR_IO_PENDING)
        ok = GetOverlappedResult(device.handle, &overlapped, &done, TRUE);

    *error = ok ? 0 : GetLastError();

    if (ok && done != size) {
        *error = ERROR_HANDLE_EOF;

        return false;
    }

    return ok;
}

bool do_io(bool write, uint64_t offset, void* data, DWORD size, HANDLE event) {
    DWORD error;

    if (try_io(write, offset, data, size, event, &error))
        return true;

    fail("%s at %llu (%lu bytes): error %lu\n", write ? "write" : "read", offset, size, error);

    return false;
}

void flush_device(void) {
    if (!FlushFileBuffers(device.handle))
        fail("flush: error %lu\n", GetLastError());
}

bool trim_range(HANDLE h, uint64_t offset, uint64_t length, DWORD flags) {
    struct {
        DEVICE_MANAGE_DATA_SET_ATTRIBUTES attributes;
        DEVICE_DATA_SET_RANGE range;
    } request = { 0 };
    DWORD done;

    request.attributes.Size = sizeof(request.attributes);
    request.attributes.Action = DeviceDsmAction_Trim;
    request.attributes.Flags = flags;
    request.attributes.DataSetRangesOffset = offsetof(__typeof__(request), range);
    request.attributes.DataSetRangesLength = sizeof(request.range);
    request.range.StartingOffset = (LONGLONG)offset;
    request.range.LengthInBytes = length;

    return DeviceIoControl(h, IOCTL_STORAGE_MANAGE_DATA_SET_ATTRIBUTES, &request, sizeof(request), NULL, 0, &done,
                           NULL);
}

static HANDLE open_shared(const wchar_t* path, DWORD access) {
    return CreateFileW(path, access, FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);
}

int trim(const wchar_t* path, uint64_t offset, uint64_t length, DWORD flags) {
    HANDLE h = open_shared(path, GENERIC_READ | GENERIC_WRITE);

    if (h == INVALID_HANDLE_VALUE) {
        printf("TRIM_FAILED open %lu\n", GetLastError());

        return 1;
    }

    if (trim_range(h, offset, length, flags))
        printf("TRIM_OK\n");
    else
        printf("TRIM_FAILED %lu\n", GetLastError());

    CloseHandle(h);

    return 0;
}

int hold(const wchar_t* path, DWORD seconds, bool read_only) {
    HANDLE h = open_shared(path, read_only ? GENERIC_READ : GENERIC_READ | GENERIC_WRITE);

    if (h == INVALID_HANDLE_VALUE) {
        printf("HOLD_FAILED %lu\n", GetLastError());

        return 1;
    }

    printf("HOLDING\n");
    fflush(stdout);
    Sleep(seconds * 1000);
    CloseHandle(h);

    return 0;
}
